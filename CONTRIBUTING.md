# 参与 Lanbrd

欢迎提交中文或英文 Issue 和 PR。请先搜索[已有问题](https://github.com/222twotwotwo/Lanbrd/issues)，较大的功能建议可以先讨论使用场景。涉及安全的问题请按[安全政策](SECURITY.md)私密提交。

## 开发与验证

1. Fork 仓库，从最新的 `main` 创建分支。按 [中文 README](README.zh-CN.md#源码运行与验证) 配置 Windows x64、Go 和 MinGW-w64。检查网页脚本还需要 Node.js 24。
2. 一个 PR 聚焦一个问题。修复缺陷时，提供可复现的步骤，尽量添加回归测试。保留其他人的版权声明，确保新增素材可以公开分发。
3. 提交前在仓库根目录运行以下命令。格式检查应无输出。

```powershell
gofmt -l .
node --check web/app.js
go mod tidy -diff
go mod verify
go vet ./...
go test -count=1 ./...
go build -trimpath -ldflags="-H=windowsgui -s -w" -o dist/Lanbrd.exe .
```

4. 向 `main` 提交 PR，说明动机、影响和验证结果。修改采集、音频、鼠标或隐私功能时，请注明实测环境和未验证的场景。仅在获得许可的测试桌面上执行交互式测试。
5. 提交前检查差异，排除构建产物、个人路径、主机窗口截图、密钥和二维码。贡献的原创内容以本项目的 [MIT 许可证](LICENSE) 发布。

## 发布流程

维护者在通过 CI 的 `main` 提交上创建并推送 `v主版本.次版本.修订号` 格式的标签。GitHub Actions 会重新测试、构建并生成 Windows x64 压缩包，校验 SHA-256 后发布到 GitHub Releases。普通 PR 无发布权限。

本机可在构建完成后用 PowerShell 7 运行 `./scripts/package.ps1`，检查 `dist` 中的 ZIP 和校验文件。新增依赖时请核对许可证及其额外声明要求。
