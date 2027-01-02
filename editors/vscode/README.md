# phplsp · PHP Language Server

在 VS Code 中编写 PHP 8 和 Laravel 项目。Windows x64 安装包内置 Go 语言服务器。安装后打开受信任的 PHP 项目即可使用，无需安装 Go、Node.js、PHP 或额外的语言服务程序。

## 开始使用

1. 在扩展面板的「…」菜单选择「从 VSIX 安装」，选择 Windows x64 安装包。
2. 打开根目录包含 `composer.json` 或项目内包含 PHP 源文件的受信任文件夹。无需打开 PHP 文件，状态栏会显示索引进度，索引后继续后台诊断。未检测到项目时，服务器会等到你打开 PHP 文件再启动。
3. 在类名或方法名上按 F12 跳转定义，用 Ctrl+Space 补全，Ctrl+. 查看当前可用的修复。点击状态栏的 PHP 项可查看实际启动的服务器路径、版本及日志。

通过命令面板执行 `phplsp: Show Output` 可查看启动原因、已打开的 PHP 文档数和索引结果。VS Code 启动完成时会兜底检查，已启动的服务不会重复启动。

## 项目功能

- 支持 PHP 8.0 至 8.4 的常见语法、类型和版本诊断，以及正则表达式检查。
- 提供函数签名提示、引用查找、重命名、查找实现和导入整理。
- 悬停卡片带有 phplsp 标记，按参数、返回值和异常分组展示 PHPDoc。点击 Source 跳到声明位置。输入参数时显示当前参数的说明，悬停在行内类型提示上可查看完整类型名。
- 在类名上按 Ctrl+. 补齐抽象方法或接口方法，生成的占位方法需填写业务逻辑。按 Ctrl+Shift+R 可提取接口、提取函数、提升构造属性、修正 PSR 命名或生成 PHPDoc。提取函数需先选中表达式或连续简单语句。跨文件改名后请复核动态和字符串引用。
- 在方法调用处选择“转到声明”查看接口或父类约定，选择“转到类型定义”查看返回类型。支持折叠代码块、导入与注释，以及逐层扩展选择。
- 在 VS Code 资源管理器中移动或重命名 PSR-4 文件时，会尝试同步命名空间、类型名和引用。请检查编辑结果，尤其是字符串类名和动态调用。外部文件管理器移动文件不会触发预先改写。
- 悬停类名查看父类、接口和 Trait，悬停属性或常量查看修饰符与初始值。局部变量会显示当前推导类型、所在函数和声明位置。
- 通过 Code Lens 查看引用数和实现数。引用包括可解析的 Laravel 路由和 PHPDoc。带别名的导入只计一次，同名方法按调用对象筛选。候选过多或计数超时时可点击“查找引用”发起完整查询。
- 在函数或方法上按 Shift+Alt+H 查看调用层级。在类名或变量上用命令面板查看类型层级。
- 按符号角色高亮类型、方法、属性、参数和变量。高亮 PHP 注释中的 TODO、FIXME 和常见 `preg_*` 函数中的静态正则。颜色由当前主题和语义高亮设置决定。
- 从 PHPDoc 泛型和 Laravel 集合推导常见对象类型。在变量上悬停查看完整类型名，或通过 `editor.inlayHints.enabled` 控制行内提示。
- `A|B` 提示共同成员，`A&B` 提示两者提供的成员。经过 `instanceof` 或提前返回后，补全随当前分支调整。按 F12 可查看同名成员的多个声明。
- 在嵌套循环和集合回调中可悬停查看元素类型。对 `User|false` 或 `User|string`，用严格比较或 `is_string` 排除非对象分支后，可继续补全和跳转到 User 的成员。
- 在 `foreach ($rows as $key => $row)` 中，访问 `$rows[$key]->` 可以查看候选元素共有的成员。按引用遍历后，建议用 `unset($row)` 解除对最后一个元素的引用。
- 经过多层调用按引用赋值后，输入 `$out->` 查看写回对象的成员。函数体难以静态分析时，可用 `@param-out User $out` 指明调用后的类型。
- 对 `array{user: User, note?: string}` 等数组结构，在 `$row['']` 引号内选择键名或按 Ctrl+Space，悬停查看字段类型。输入 `$row['user']->` 可继续补全 User 的成员。
- 在 `map`、`flatMap`、`firstWhere`、`all` 和常见数组函数后继续补全对象成员。优先推荐当前类型成员、已导入的类和最近使用的变量。
- 输入 `fore`、`try`、`function` 或在表达式中输入 `fn`、`match` 选择片段。按 Tab 切换占位符。多参数调用会提示必填参数名，已有括号时只补全名称。
- 识别常见的 Laravel 路由、Eloquent 属性与关联、Facade 静态调用和容器解析。运行时动态注册的成员可能无法静态解析。
- 在 `env()`、`config()`、`view()`、`__()`、`trans()` 和 `route()` 的静态字符串中补全键名，按 F12 跳到定义，按 Shift+F12 查找引用。悬停显示来源。环境变量仅索引键名和位置，环境文件和 JSON 翻译文件在保存后刷新。
- 编辑后复查当前文件和关联文件，关闭未保存文档后恢复磁盘内容。后台扫描不会直接修改项目。

## PHP 格式化

按 Shift+Alt+F 格式化文档，选中代码后按 Ctrl+K 再按 Ctrl+F 格式化选区。若有多个格式化工具，可在“使用…格式化文档”中选择 phplsp。缩进跟随编辑器的 Tab 和空格设置。

要在输入分号、右花括号或换行时调整当前行，可将以下设置合并到已有的 [php] 配置中。扩展不会自动开启输入或保存时格式化。

```json
{
  "[php]": {
    "editor.defaultFormatter": "phplsp.phplsp-client",
    "editor.formatOnType": true
  }
}
```

## 常用命令

| 命令 | 用途 |
|---|---|
| `phplsp: Show Output` | 查看语言服务器启动和索引日志 |
| `phplsp: Restart Server` | 手动重启，例如修改 Composer 自动加载配置后 |
| `phplsp: Fix Selected Workspace Files` | 从当前诊断中选择可修复文件，检查后确认应用 |

## 设置

在设置中搜索 `phplsp`。修改 PHP 版本、索引范围、工作区诊断开关或服务器路径，扩展会自动重启服务。

扩展默认关闭内置 PHP 基础补全和 PHP 文本单词建议，避免 `DB::` 等静态调用混入全局函数和文档里的单词。内置语法检查保持原样。单词建议也会在 PHP 注释和字符串中关闭。需要恢复时，可在用户或工作区设置中将 `php.suggest.basic` 设为 `true`，或在 `[php]` 下将 `editor.wordBasedSuggestions` 设为 `"currentDocument"`。

| 设置 | 默认行为 |
|---|---|
| `phplsp.phpVersion` | 留空，按 Composer 的 config.platform.php 或 require.php 检测，未指定时使用 8.3 |
| `phplsp.workspaceDiagnostics` | 开启。关闭后仅诊断已打开文件 |
| `phplsp.indexVendor` | 关闭。默认利用 Composer 映射按需读取依赖 |
| `phplsp.indexExclude` | 默认 `["**/.scratch/**"]`。支持相对路径、`*`、`?` 和整段 `**`。自定义列表替换默认值，设为 `[]` 可恢复扫描临时目录 |
| `phplsp.serverPath` | 留空，使用内置服务器。可在本机用户设置中指定其他可执行文件的绝对路径 |
| `phplsp.trace.server` | 关闭。排查协议问题时可启用，详细日志可能包含源码 |

按需合并以下设置，可在手动保存时清理未使用的导入、修复简单的废弃插值和部分隐式可空参数。

```json
{
  "[php]": {
    "editor.codeActionsOnSave": {
      "source.fixAll.phplsp": "explicit"
    }
  }
}
```

## 使用提示

- 适用 Windows x64 本地工作区，VS Code 1.85 或更高版本。若使用远程开发，需匹配远端扩展宿主的平台。
- 若同一位置出现重复的补全或诊断，可在当前工作区停用其他提供相同能力的 PHP 扩展。
- 如果无法启动，先检查工作区信任状态、输出面板和 `phplsp.serverPath`。从旧开发配置迁移时，清空该设置即可使用内置服务器。

## 源码与许可

参见 [GitHub 仓库](https://github.com/weeisc/phplsp)、[构建与测试](https://github.com/weeisc/phplsp/blob/main/docs/development.md) 和 [MIT 许可证](https://github.com/weeisc/phplsp/blob/main/LICENSE)。安装包附带 `LICENSE.txt` 和 `THIRD_PARTY_NOTICES.txt`。
