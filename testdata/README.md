# 测试样本

集成测试和 WebUI 测试需要以下真实样本（不随仓库分发，请自行放入本目录）：

- `helloworld.apk`：任意正常 APK
- `scene.apk`：任意正常 APK（名称、版本随意）
- `sortify.zip`：任何根目录含 `module.prop` 的模块 zip

缺少样本时，集成测试会自动跳过依赖真实 APK 的用例，其余用例照常运行。
