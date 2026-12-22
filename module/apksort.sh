#!/system/bin/sh
# WebUI / 操作按钮 / 开机服务统一从这里调用原生组件。
# 只有原生组件解析配置与请求，这里不 source 任何用户配置。
MODDIR=${0%/*}
STATE=${APKSORT_STATE_DIR:-/data/adb/apksort}
STORAGE=${APKSORT_STORAGE_ROOT:-/sdcard}
HELPER="$MODDIR/bin/apksort"

if [ ! -x "$HELPER" ]; then
    printf '%s\n' '{"ok":false,"error":"缺少 apksort 原生组件，请重新安装完整的模块 ZIP。"}'
    exit 1
fi
if [ ! -f "$STATE/config.json" ] || [ ! -f "$STATE/history.json" ]; then
    mkdir -p "$STATE" 2>/dev/null
    chmod 0700 "$STATE" 2>/dev/null
    if ! "$HELPER" --state "$STATE" --storage "$STORAGE" --module "$MODDIR" init >/dev/null 2>&1; then
        printf '%s\n' '{"ok":false,"error":"设置目录初始化失败，请检查 /data/adb/apksort 是否可写。"}'
        exit 1
    fi
fi
exec "$HELPER" --state "$STATE" --storage "$STORAGE" --module "$MODDIR" "$@"