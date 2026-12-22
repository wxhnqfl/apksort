#!/system/bin/sh
# 模块管理器的「操作」按钮：立即整理一次并输出结果。
MODDIR=${0%/*}
exec sh "$MODDIR/apksort.sh" run