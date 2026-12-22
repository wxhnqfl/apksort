package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// Hold 是撤销保护记录：撤销整理后放回原位置的文件不参与再次整理，
// 直到文件被修改/重新下载（size 或 mtime 变化）或被用户手动放行。
type Hold struct {
	Path  string `json:"path"`
	Size  int64  `json:"size"`
	Mtime int64  `json:"mtime"`
	Time  int64  `json:"time"`
}

func holdsPath(state string) string { return filepath.Join(state, "holds.json") }

// readHolds 区分“没有保护记录”和“文件损坏”。损坏时调用方必须停止整理或明确提示，
// 不能把空列表当成真实状态，否则撤销保护会被静默绕过。
func readHolds(state string) ([]Hold, error) {
	data, err := os.ReadFile(holdsPath(state))
	if err != nil {
		if os.IsNotExist(err) {
			return []Hold{}, nil
		}
		return nil, err
	}
	var holds []Hold
	if err := json.Unmarshal(data, &holds); err != nil {
		return nil, errors.New("撤销保护文件格式错误：" + err.Error())
	}
	if holds == nil {
		holds = []Hold{}
	}
	return holds, nil
}

// loadHolds 供只需要只读展示的兼容调用使用；会改文件的逻辑必须使用 readHolds。
func loadHolds(state string) []Hold {
	holds, _ := readHolds(state)
	return holds
}

func saveHolds(state string, holds []Hold) error {
	if holds == nil {
		holds = []Hold{}
	}
	data, err := json.MarshalIndent(holds, "", "  ")
	if err != nil {
		return err
	}
	return atomicWriteFile(holdsPath(state), append(data, '\n'), 0o600)
}

// upsertHold 在内存中新增或更新保护记录，批量撤销时只需最后落盘一次。
func upsertHold(holds []Hold, path string, fi os.FileInfo) []Hold {
	h := Hold{Path: path, Size: fi.Size(), Mtime: fi.ModTime().UnixNano(), Time: nowUnix()}
	for i := range holds {
		if holds[i].Path == path {
			holds[i] = h
			return holds
		}
	}
	return append(holds, h)
}

func addHold(state, path string) error {
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	holds, err := readHolds(state)
	if err != nil {
		return err
	}
	return saveHolds(state, upsertHold(holds, path, fi))
}

// releaseHolds 解除保护：all=true 放行全部；否则必须给出要放行的文件路径。返回剩余的保护列表。
func releaseHolds(state, path string, all bool) ([]Hold, error) {
	if all {
		if err := saveHolds(state, []Hold{}); err != nil {
			return nil, err
		}
		return []Hold{}, nil
	}
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("缺少要放行的文件路径")
	}
	holds, err := readHolds(state)
	if err != nil {
		return nil, err
	}
	out := make([]Hold, 0, len(holds))
	for _, h := range holds {
		if h.Path == path {
			continue
		}
		out = append(out, h)
	}
	if err := saveHolds(state, out); err != nil {
		return nil, err
	}
	return out, nil
}
