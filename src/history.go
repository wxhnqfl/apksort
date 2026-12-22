package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

const maxHistoryRuns = 30

// Run 是一次整理运行的记录，用于 WebUI 历史与撤销。
type Run struct {
	ID             string  `json:"id"`
	Trigger        string  `json:"trigger"` // manual | auto
	StartedAt      int64   `json:"startedAt"`
	FinishedAt     int64   `json:"finishedAt"`
	Undone         bool    `json:"undone"`
	Summary        Summary `json:"summary"`
	Items          []Item  `json:"items"`
	UndoRestored   int     `json:"undoRestored,omitempty"`
	UndoConflicted int     `json:"undoConflicted,omitempty"`
	UndoFailed     int     `json:"undoFailed,omitempty"`
	UndoRemaining  int     `json:"undoRemaining,omitempty"`
}

type History struct {
	Runs []Run `json:"runs"`
}

func historyPath(state string) string { return filepath.Join(state, "history.json") }

func readHistory(state string) (History, error) {
	h := History{Runs: []Run{}}
	data, err := os.ReadFile(historyPath(state))
	if err != nil {
		if os.IsNotExist(err) {
			return h, nil
		}
		return h, err
	}
	if err := json.Unmarshal(data, &h); err != nil {
		return History{Runs: []Run{}}, errors.New("整理历史文件格式错误：" + err.Error())
	}
	if h.Runs == nil {
		h.Runs = []Run{}
	}
	return h, nil
}

// loadHistory 供测试及只读兼容调用使用；会改历史或文件的逻辑必须使用 readHistory。
func loadHistory(state string) History {
	h, _ := readHistory(state)
	return h
}

func saveHistory(state string, h History) error {
	if h.Runs == nil {
		h.Runs = []Run{}
	}
	if len(h.Runs) > maxHistoryRuns {
		h.Runs = h.Runs[:maxHistoryRuns]
	}
	data, err := json.MarshalIndent(h, "", "  ")
	if err != nil {
		return err
	}
	return atomicWriteFile(historyPath(state), append(data, '\n'), 0o600)
}

func historyItems(items []Item) []Item {
	out := []Item{}
	for _, it := range items {
		if it.Status == "moved" || it.Status == "dedupe" || it.Status == "error" {
			out = append(out, it)
		}
	}
	return out
}

// recordRun 保存一次真正改动了文件的运行；没有移动/去重时不写历史，
// 避免一个坏 APK 让每次自动扫描都刷出一条记录。
// lastItems 供 last.json 展示：跳过项也写进去，方便在“上次检查结果”里看到为什么没动。
func lastItems(items []Item) []Item {
	out := []Item{}
	for _, it := range items {
		if it.Status == "moved" || it.Status == "dedupe" || it.Status == "error" || it.Status == "skipped" {
			out = append(out, it)
		}
	}
	return out
}

func recordRun(state, trigger string, items []Item, sum Summary, startedAt, finishedAt int64) (bool, error) {
	if sum.Moved == 0 && sum.Deduped == 0 {
		return false, nil
	}
	kept := historyItems(items)
	h, err := readHistory(state)
	if err != nil {
		return false, err
	}
	id := fmt.Sprintf("run-%d", finishedAt)
	for n := 2; ; n++ {
		dup := false
		for i := range h.Runs {
			if h.Runs[i].ID == id {
				dup = true
				break
			}
		}
		if !dup {
			break
		}
		id = fmt.Sprintf("run-%d-%d", finishedAt, n)
	}
	run := Run{
		ID:         id,
		Trigger:    trigger,
		StartedAt:  startedAt,
		FinishedAt: finishedAt,
		Summary:    sum,
		Items:      kept,
	}
	h.Runs = append([]Run{run}, h.Runs...)
	if err := saveHistory(state, h); err != nil {
		return false, err
	}
	return true, nil
}

type UndoResult struct {
	RunID      string `json:"runId"`
	FinishedAt int64  `json:"finishedAt"`
	Restored   int    `json:"restored"`
	Conflicted int    `json:"conflicted"`
	Failed     int    `json:"failed"`
	Note       string `json:"note,omitempty"`
}

// undoLast 撤销最近一次仍有已移动文件的整理运行（包括上一次只撤销了一部分的情况）。
// 只把文件从目标路径移回原路径；原路径被占用、目标文件已被移走时计为冲突，不改动其他文件。
// 全部恢复后才把整次运行标为已撤销；部分恢复会保存进度，排除冲突后可以继续撤销剩余文件。
// 一个都没恢复时不改历史。调用方需要持有 run.lock。
func undoLast(state string) (UndoResult, error) {
	return undoRun(state, "")
}

// undoRun 撤销指定 ID 的运行；runID 为空时撤销最近一次仍有已移动文件的运行。
func undoRun(state, runID string) (UndoResult, error) {
	h, err := readHistory(state)
	if err != nil {
		return UndoResult{}, err
	}
	idx := -1
	for i := range h.Runs {
		if runID != "" && h.Runs[i].ID != runID {
			continue
		}
		hasMoved := false
		for _, it := range h.Runs[i].Items {
			if it.Status == "moved" {
				hasMoved = true
				break
			}
		}
		if hasMoved {
			idx = i
			break
		}
	}
	if idx < 0 {
		if runID != "" {
			return UndoResult{}, errors.New("这条记录没有可撤销的文件")
		}
		return UndoResult{}, errors.New("没有可以撤销的整理记录")
	}
	run := &h.Runs[idx]
	// addHold 在每次恢复后都会读取保护文件。先检查一次，避免文件已经移回源目录，
	// 才发现 holds.json 损坏、无法写入保护，导致自动整理马上又把文件移走。
	holds, herr := readHolds(state)
	if herr != nil {
		return UndoResult{}, fmt.Errorf("读取撤销保护失败，已取消撤销：%v", herr)
	}
	res := UndoResult{RunID: run.ID, FinishedAt: run.FinishedAt}
	var holdErr error
	replacedRestored := 0
	for i := len(run.Items) - 1; i >= 0; i-- {
		it := &run.Items[i]
		if it.Status != "moved" {
			continue
		}
		if it.Dest == "" {
			res.Conflicted++
			continue
		}
		fi, lerr := os.Lstat(it.Dest)
		if lerr != nil || !fi.Mode().IsRegular() {
			res.Conflicted++ // 目标文件已被移走/删除，或已被替换成别的类型
			continue
		}
		if fileExists(it.Source) {
			res.Conflicted++
			continue
		}
		if err := os.MkdirAll(filepath.Dir(it.Source), 0o755); err != nil {
			res.Failed++
			continue
		}
		if err := moveFile(it.Dest, it.Source); err != nil {
			if errors.Is(err, errDestinationExists) {
				res.Conflicted++
			} else {
				res.Failed++
			}
			continue
		}
		it.Status = "undone"
		it.Reason = "已撤销，文件已放回原位置（不会再次自动整理，重新下载或手动放行后恢复）"
		if it.Replaced {
			it.Reason = "已撤销，新文件已放回原位置；整理时被它覆盖的旧文件已无法找回"
			replacedRestored++
		}
		if fi, statErr := os.Stat(it.Source); statErr != nil {
			if holdErr == nil {
				holdErr = fmt.Errorf("文件已恢复，但读取保护信息失败：%v", statErr)
			}
		} else {
			holds = upsertHold(holds, it.Source, fi)
		}
		res.Restored++
	}
	if res.Restored == 0 && (res.Conflicted > 0 || res.Failed > 0) {
		// 一个文件都没恢复：不改历史，保留撤销入口，排除冲突后可以再试。
		return res, fmt.Errorf("撤销未恢复任何文件：冲突 %d 个、失败 %d 个（目标文件可能已被移走，或原位置已有同名文件）", res.Conflicted, res.Failed)
	}
	// 整批恢复只写一次保护文件，避免 N 个文件产生 N 次完整 JSON 读写。
	if res.Restored > 0 {
		if herr := saveHolds(state, holds); herr != nil {
			if holdErr == nil {
				holdErr = fmt.Errorf("文件已恢复，但写入撤销保护失败：%v", herr)
			} else {
				holdErr = fmt.Errorf("%v；保存撤销保护也失败：%v", holdErr, herr)
			}
		}
	}
	remaining := 0
	for i := range run.Items {
		if run.Items[i].Status == "moved" {
			remaining++
		}
	}
	run.Undone = remaining == 0
	run.UndoRestored += res.Restored
	run.UndoConflicted = res.Conflicted
	run.UndoFailed = res.Failed
	run.UndoRemaining = remaining
	if replacedRestored > 0 {
		res.Note = fmt.Sprintf("其中 %d 个是覆盖整理，被替换的旧文件无法找回。", replacedRestored)
	}
	if err := saveHistory(state, h); err != nil {
		return res, fmt.Errorf("文件已恢复，但撤销进度保存失败：%v", err)
	}
	if holdErr != nil {
		return res, holdErr
	}
	return res, nil
}

func nowUnix() int64 { return time.Now().Unix() }
