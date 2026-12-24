#!/system/bin/sh
# 安装脚本：选择本机架构的原生组件，初始化设置目录。
STATE=/data/adb/apksort
ui_print "- APK 与模块自动整理 v1.9（作者：芥末耶的天）"
case "$ARCH" in
    arm64|arm|x64|x86) APKSORT_ARCH=$ARCH ;;
    *) abort "不支持的架构：$ARCH" ;;
esac
HELPER="$MODPATH/bin/$APKSORT_ARCH/apksort"
[ -f "$HELPER" ] || abort "缺少原生组件，请安装完整的模块 ZIP。"
cp "$HELPER" "$MODPATH/bin/apksort" || abort "原生组件安装失败。"
set_perm "$MODPATH/bin/apksort" 0 0 0755
for script in action.sh service.sh apksort.sh uninstall.sh; do
    set_perm "$MODPATH/$script" 0 0 0755
done
# 通用 ZIP 带四个架构，安装后只保留本机架构。
for architecture in arm64 arm x64 x86; do
    rm -rf "$MODPATH/bin/$architecture"
done
mkdir -p "$STATE" || abort "无法创建状态目录。"
chmod 0700 "$STATE" || abort "无法设置状态目录权限。"
if [ ! -f "$STATE/config.json" ]; then
    "$MODPATH/bin/apksort" --state "$STATE" --storage "${APKSORT_STORAGE_ROOT:-/sdcard}" --module "$MODPATH" init >"$STATE/install.log" 2>&1 || abort "设置初始化失败，详见 $STATE/install.log。"
    ui_print "- 默认设置已创建：APK → Download/APK，模块 → Download/模块。"
else
    ui_print "- 已保留现有设置。"
fi
rm -f "$STATE/install.log"
ui_print "- 安装完成，重启后在模块 WebUI 里修改文件夹或模板。"