# 开发与测试

[返回首页](../README.md) · [功能与限制](features.md)

以下命令均从仓库根目录运行。服务端需要 Go 1.24 或更高版本和支持 CGO 的 C 编译器。运行冒烟测试需要 Node.js，制作 VSIX 建议使用 Node.js 22 或更高版本和 npm。Windows x64 可以使用 Zig 或 MinGW-w64。

## 构建服务端

Windows PowerShell 下执行：

```powershell
.\scripts\build.ps1
.\bin\phplsp.exe --version
```

脚本从 PATH 查找 Go。若 Go 不在 PATH，可用 `-GoExe` 指定本机的 `go.exe`。没有设置 `CC` 且 PATH 中有 Zig 时，构建脚本会使用 `zig cc`。

在已有 C 编译器的 Linux 或 macOS 环境中，可直接使用 Go 工具链：

```sh
export CGO_ENABLED=1
go build -o bin/phplsp ./cmd/phplsp
./bin/phplsp --version
```

服务端使用标准输入和标准输出交换 LSP 消息，日志写入标准错误。运行 `phplsp --stdio` 后会等待客户端初始化请求。

## 自动化测试

在 Windows 上用 Zig 运行 Go 测试时，在当前 PowerShell 会话设置以下变量。使用已配置好的 GCC 时可省略 `CC` 和 `CXX` 两行。

```powershell
$env:CGO_ENABLED = "1"
$env:CC = "zig cc"
$env:CXX = "zig c++"
go test ./...
go vet ./...
node scripts/smoke-test.mjs
```

冒烟测试会启动 `bin/` 中已编译的服务端，使用 [sample-php](../sample-php) 验证初始化、诊断、补全、跳转、重命名、Laravel 类型推导与关闭流程。修改 Go 代码后请先重新构建。

## 调试 VS Code 扩展

安装锁文件指定的客户端依赖，再打开一个独立的扩展开发窗口。

```powershell
npm.cmd ci --prefix editors/vscode --ignore-scripts
code --disable-extensions --extensionDevelopmentPath="$PWD/editors/vscode" "$PWD/sample-php"
```

开发模式默认运行仓库 `bin/` 下的服务端。若已设置 `phplsp.serverPath`，该设置优先。执行 `phplsp: Show Output` 查看启动路径和索引进度，重新编译后可执行 `phplsp: Restart Server`。

[启动测试](../scripts/startup-test.cjs) 用于在隔离的 VS Code 测试宿主中验证自动激活。将 `--extensionDevelopmentPath` 指向解包后的 VSIX 中的 `extension` 目录，`--extensionTestsPath` 指向该脚本，使用独立的 `--user-data-dir`，启动时只传入项目文件夹。设置 `PHPLSP_STARTUP_CASE` 选择测试场景。

| 值 | 测试目录 |
| --- | --- |
| `composer` | 根目录含 `composer.json` |
| `plain` | 含 PHP 文件，根目录没有 `composer.json` |
| `idle` | 空目录，另将 `PHPLSP_LATE_FILE` 指向目录外的 PHP 示例文件 |

## 制作 Windows x64 VSIX

```powershell
.\scripts\package-vsix.ps1
```

脚本重新编译服务端，在 `bin/vsix-tools` 中准备固定版本的打包工具，检查客户端依赖和版本号，将扩展、服务端及许可文件一起打包，最后打印 `dist/` 下的文件路径与 SHA-256。首次运行需要访问 Go 模块源和 npm 仓库。若客户端依赖与锁文件不一致，请重新执行 `npm.cmd ci --prefix editors/vscode --ignore-scripts`。

发布新版本时，先更新 [ServerVersion](../internal/server/server.go) 和[更新记录](../editors/vscode/CHANGELOG.md)，再执行 `.\scripts\package-vsix.ps1 -SyncVersion` 同步客户端清单与锁文件。脚本不会创建 Git 提交或标签。升级依赖时，请核对[第三方许可声明](../editors/vscode/THIRD_PARTY_NOTICES.txt)。
