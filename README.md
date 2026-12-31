# phplsp

phplsp 是用 Go 编写的 PHP 8 语言服务器，使用 Tree-sitter 增量解析源码，通过 LSP 与编辑器通信。仓库包含 VS Code 扩展、Neovim 配置示例和一个可用于验证跳转与补全的 PHP 项目。

[功能与限制](docs/features.md) · [VS Code 设置](editors/vscode/README.md) · [开发与测试](docs/development.md) · [版本记录](editors/vscode/CHANGELOG.md) · [MIT 许可](LICENSE)

## 快速开始

### VS Code · Windows x64

已有 VSIX 时，在 VS Code 1.85 或更高版本中运行 **Extensions: Install from VSIX...**，选择安装包。扩展内置语言服务器，使用时无需安装 Go、Node.js 或 PHP。

从源码制作安装包需要 Go 1.24 或更高版本、Zig 或 MinGW-w64、Node.js（建议 22 或更高版本）和 npm。把工具加入 PATH，在 PowerShell 中执行：

```powershell
git clone https://github.com/weeisc/phplsp.git
cd phplsp
.\scripts\package-vsix.ps1
```

脚本会下载构建依赖，并在 `dist/` 目录生成 `phplsp-client-<版本>-win32-x64.vsix`。安装后，打开受信任的 PHP 项目文件夹。扩展会检测 `composer.json` 或 PHP 文件并开始索引。点击状态栏的 **PHP** 可查看进度和启动日志。

### Neovim 与其他 LSP 客户端

在仓库根目录构建独立服务端。需要 Go 和支持 CGO 的 C 编译器。

```sh
go build -o bin/phplsp ./cmd/phplsp
./bin/phplsp --version
```

将可执行文件所在目录加入 PATH，配置客户端运行 `phplsp --stdio`。Neovim 0.11 及以上可参考 [Lua 配置](editors/neovim/phplsp.lua)。Windows 用户可用 `.\scripts\build.ps1` 生成 `bin\phplsp.exe`。

## 试用补全和跳转

用 VS Code 打开 [sample-php](sample-php) 文件夹，进入 [UserController.php](sample-php/src/Http/UserController.php)。

- 在 `User::guest()` 的 `guest` 上按 F12，跳到工厂方法。
- 在 `$guest->name` 的 `name` 上按 F12，跳到构造函数中声明的属性。
- 在 `Status::` 后按 Ctrl+Space，查看枚举成员和 `tryFrom` 等方法。

下面的 PHPDoc 描述了一个包含用户对象和可选备注的数组。输入 `$row['']` 时，可以在引号内补全键名。选择 `user` 后，继续输入 `->` 可查看 `User` 的成员。

```php
use App\Models\User;

/** @param array{user: User, note?: string} $row */
function greeting(array $row): string
{
    return $row['user']->greet();
}
```

## 功能概览

| 场景 | 支持内容 |
| --- | --- |
| 编辑与导航 | 成员补全、自动导入、签名提示、声明与类型定义跳转、PHPDoc 跳转、引用和实现查找、调用层级与类型层级 |
| 代码格式化 | 整篇或选区格式化，输入时调整当前行，沿用编辑器缩进设置 |
| 代码阅读 | 折叠、智能选择范围、PHP 语义高亮与增量更新 |
| 类型推导 | 联合与交叉类型、泛型、数组结构与动态键、条件分支、循环引用和多层引用参数转发 |
| Laravel | 路由动作跳转、Eloquent 属性与关联、Facade 静态调用、容器依赖解析 |
| 诊断 | PHP 版本兼容性、未使用变量与导入、类型不匹配、方法重写、不可达代码与正则校验 |
| 重构 | PSR-4 文件移动与引用更新、重命名、提取函数和接口、实现抽象方法、构造属性提升、生成 PHPDoc 与整理导入 |

动态注册的方法、运行时拼接的类名及复杂的跨函数引用可能无法静态解析。跨文件重命名和批量修复后，请复核变更。详见[功能与限制](docs/features.md)。

## 项目配置

phplsp 默认读取 Composer 的 `config.platform.php` 或 `require.php`，没有可用版本时使用 PHP 8.3。通常无需全量索引 `vendor`。安装好项目的 Composer 依赖后，服务端会按需读取自动加载映射。

例如，下面的 VS Code 设置将目标版本固定为 PHP 8.2，并排除生成目录：

```json
{
  "phplsp.phpVersion": "8.2",
  "phplsp.indexExclude": ["**/.scratch/**", "app/Generated/**"]
}
```

扩展默认关闭 VS Code 内置的 PHP 基础补全和 PHP 单词建议，保留内置语法检查。可在[扩展设置说明](editors/vscode/README.md)中查看恢复方式、工作区诊断和保存时修复选项。

## 反馈与许可

提交 [Issue](https://github.com/weeisc/phplsp/issues) 时请附上 phplsp 版本、目标 PHP 版本和最小复现示例。详细协议日志可能包含源码和本机路径，请先脱敏。

项目使用 [MIT 许可证](LICENSE)。依赖组件的版权与许可见[第三方声明](editors/vscode/THIRD_PARTY_NOTICES.txt)。
