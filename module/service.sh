#!/system/bin/sh
# 开机启动守护进程：等存储就绪、系统启动完成后再开始自动整理。
MODDIR=${0%/*}
STORAGE=${APKSORT_STORAGE_ROOT:-/sdcard}
STATE=${APKSORT_STATE_DIR:-/data/adb/apksort}
(
    while [ ! -d "$STORAGE" ] || [ ! -r "$STORAGE" ]; do
        [ -d "$MODDIR" ] || exit 0
        [ ! -f "$MODDIR/disable" ] && [ ! -f "$MODDIR/remove" ] || exit 0
        sleep 5
    done
    if command -v getprop >/dev/null 2>&1; then
        while [ "$(getprop sys.boot_completed)" != "1" ]; do
            [ -d "$MODDIR" ] || exit 0
            [ ! -f "$MODDIR/disable" ] && [ ! -f "$MODDIR/remove" ] || exit 0
            sleep 5
        done
    fi
    [ -d "$MODDIR" ] || exit 0
    [ ! -f "$MODDIR/disable" ] && [ ! -f "$MODDIR/remove" ] || exit 0
    mkdir -p "$STATE" || exit 1
    chmod 0700 "$STATE" || exit 1
    sh "$MODDIR/apksort.sh" daemon >"$STATE/service.log" 2>&1
) &