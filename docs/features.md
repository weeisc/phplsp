# phplsp 功能与限制

[返回首页](../README.md) · [VS Code 配置](../editors/vscode/README.md)

[服务与索引](#服务与索引) · [补全与类型推导](#补全与类型推导) · [代码导航与重构](#代码导航与重构) · [诊断与自动修复](#诊断与自动修复)

## 服务与索引

### 语言服务与编辑器集成

- LSP JSON-RPC 2.0 `stdio` 通信（`initialize` / `initialized` / `shutdown` / `exit`）
- 文档同步与增量解析（`didOpen` / `didChange` / `didSave` / `didClose`）
- UTF-16 / UTF-8 位置编码协商与 Windows `file:///` 盘符大小写归一化
- **PHP 版本配置与兼容性诊断**：
  - 自动读取工作区 `composer.json` 的 `config.platform.php` / `require.php`
  - 可通过 `initializationOptions.phpVersion`（如 `"8.1"` / `"8.2"` / `"8.3"`）覆盖
  - 标记 8.2 / 8.3 / 8.4 超出目标版本的新语法
- **语法与语义诊断**（支持拉取或推送）：
  - Tree-sitter 容错语法诊断
  - PHP 废弃特性提示与 `preg_*` 正则表达式校验
  - PHP 8.3 `#[Override]` 检查，支持全限定名和导入别名
  - `readonly` 属性非法重新赋值检查（PHP 8.3 模式下自动允许 `__clone()` 中重新初始化）
- **工作区索引与内置 Stubs**：
  - `composer.json` PSR-4 映射与按需惰性加载（默认跳过 `vendor`、`node_modules`、`.git`）
  - 读取 Composer 生成的 `autoload_psr4.php` 和 `autoload_classmap.php`，按需加载依赖
  - 客户端发送 `workspace/didChangeWatchedFiles` 时更新新增、修改和删除的 PHP 文件，打开的文档以编辑器内容为准
  - 内置按版本过滤的核心类型与函数（如 8.1 `UnitEnum`/`BackedEnum`/`Fiber`/`array_is_list`、8.2 `AllowDynamicProperties`/`SensitiveParameter`、8.3 `Override`/`json_validate`）
- **编辑器能力**：
  - `textDocument/documentSymbol`
  - `workspace/symbol`
  - `textDocument/definition`
  - `textDocument/hover`（Markdown 签名 + PHPDoc 摘要）
  - `textDocument/completion`（`$var->` / `$this->` / `Foo::` / `Enum::` 含 `cases`/`from`/`tryFrom` / `use` / 局部变量 / 自动添加 `use` 的 `additionalTextEdits`）
  - `textDocument/signatureHelp`（支持位置参数与 PHP 8.0+ Named Arguments 高亮）
  - `textDocument/references`、`textDocument/documentHighlight` 和 `textDocument/inlayHint`（位置参数名、局部变量类型）
  - 成员补全按调用位置过滤 `private` 和 `protected`，支持继承、Trait 和构造器提升属性

### 工作区性能

- VS Code 状态栏显示扫描状态、索引百分比和已处理文件数。就绪后，悬停可查看耗时和缓存命中数。其他客户端可通过 `initializationOptions.indexProgress: true` 订阅 `phplsp/indexProgress`，使用该选项时请在初始化响应后发送 `initialized`。
- 最多 4 个后台解析器分批建立索引，每批最多 64 个文件。批次之间会优先处理已打开文件直接引用的类、接口和 Trait。优先使用 Composer classmap 和 PSR-4，找不到映射时用工作区内唯一匹配的文件名调整顺序。仍遵守原有目录过滤和文件大小限制。
- 初次扫描期间，跨文件跳转和悬停可能暂时查不到未索引的声明，补全会标记为 `isIncomplete`。索引完成后会自动重新检查已打开的文档，已更改或关闭的文档不会收到旧快照的诊断。
- 局部变量重命名和未使用导入清理可在扫描期间执行。函数和方法的参数可能涉及其他文件的命名实参，仍会等待完整索引。
- `workspace/symbol` 和 `textDocument/references` 在后台等待完整索引，最多同时运行 2 个查询。客户端可以用 `$/cancelRequest` 取消等待中或运行中的查询，服务端返回 `-32800`。
- 查找引用先按标识符筛选候选文件，再解析并核对符号。高频名称仍可能匹配大量文件。引用查询使用打开文档的快照，后台扫描不会覆盖未保存的编辑。
- 引用列表和 Code Lens 计入能静态解析的 Laravel 路由 action、可调用控制器的 `__invoke`、PHPDoc 类型和 `@see` 成员。普通字符串和注释说明不计入。查找引用新增的字符串及注释位置不会自动参与符号重命名。
- 带别名的导入按一条引用统计，别名在其他位置的使用单独计数。联合类型调用若能跳到多个声明，可从每个声明反查该调用，同一位置只列一次。
- 缓存位于系统用户缓存目录的 `phplsp` 子目录（Windows 为 `%LOCALAPPDATA%\phplsp`），按工作区和位置编码隔离。缓存包含磁盘文件的符号、签名、PHPDoc、位置和标识符指纹。重启仍会读文件核对内容摘要，命中时跳过解析。缓存损坏或不可写时可继续使用内存索引。关闭服务器后可删除该缓存目录，下次启动会重建。
- 服务端日志会输出扫描文件数、缓存命中数和耗时。可连续启动两次同一工作区对比冷启动与缓存命中情况。

## 补全与类型推导

### 类型推导范围

补全、定义跳转、悬停、参数提示和引用查询共用对象类型推导。支持有类型的参数、属性、函数和方法返回值、变量赋值、链式调用与空安全访问，也能解析 `self`、`static`、`parent` 及命名空间别名。缺少具体声明时，可从 PHPDoc 的 `@param`、`@return`、`@var` 读取类型。

在 PHPDoc 的 `@param`、`@return`、`@throws`、`@var` 等类型名上按 F12 或 Ctrl+单击，可跳到类、接口或枚举声明。支持导入别名、完整命名空间、可空类型、联合类型以及泛型参数中的类名。

`@see` 也支持跳转和悬停。例如 `@see \Illuminate\Database\Connection`、`@see Connection::beginTransaction()`、`@see Connection::$name` 和 `@see Example::CONST_NAME`。点击类名可定位类声明，点击成员可定位成员声明。

当 `if/elseif/else`、三元表达式、`switch`、`match` 或工厂方法返回多种已知对象时，补全优先展示各分支共有的公开方法，F12 可以返回多个定义。缺少类型信息或存在不确定的赋值时，部分调用仍无法解析。没有 PHP 源文件的内置方法只提供补全与悬停。

缺少参数类型时，可以沿同类方法、局部闭包和部分跨文件调用追踪实参。支持批量查询回调、类名变量的静态调用、常量驱动表中各行都使用 `::class` 的列，以及 `__call` 将方法名转交给缓存对象的常见写法。正向 `method_exists` 条件可以缩小候选范围。遇到未知实参、递归或过多分支时会停止推导。跨文件结果依赖工作区索引。

在示例项目的 [UserController.php](../sample-php/src/Http/UserController.php) 中，`$guest = User::guest()` 的返回类型为 `self`，因此可在 `$guest->` 后补全 `name` 并跳转到 `User.php` 中的构造器提升属性。

### Laravel 类型推导

- **Eloquent 属性**来自类的 `@property`、`@property-read`、`@property-write`、`$fillable`、`$attributes`、`$appends`、`$casts`、`casts()` 和访问器。只有名称时显示 `mixed`。支持传统 `getXxxAttribute()` 和部分 `Attribute::make(get: ...)` 写法。虚拟属性可跳转到来源，不支持直接重命名。
- **模型和关联**支持常见的 `find`、`where`、`firstOrFail`、`get` 调用。单个关联按目标类推导，多个关联保留集合元素类型。例如 `$user->posts->first()`、`$user->posts()->where(...)->first()` 和遍历 `$user->posts` 的循环变量都可推导为 `Post`。
- **路由跳转**在 `$router->post('/orders', [OrderController::class, 'store'])` 的 `store` 上按 F12 或 Ctrl+单击可跳到控制器方法，在引号内按 Ctrl+Space 可补全公开方法名。支持 `Route::`、链式路由、导入别名、`Controller@method`、`Controller::class . '@method'`、`uses`、控制器分组及单动作控制器（在 `::class` 的 `class` 上跳到 `__invoke`）。工作区索引跳过根目录下的 `storage/framework` 和 `storage/logs`，避免其中的副本覆盖应用声明。
- **服务宏和辅助函数**识别服务提供者在 `boot()`、`register()` 中直接注册的 `Request::macro('name', function () {...})` 等字面量闭包宏，支持无参数的 `request()`、`response()`、`now()` 和 `today()`。
- **自定义查询**支持 Trait 中返回 Builder 的 `query()`、通过 `newEloquentBuilder()` 指定的自定义 Builder 和模型局部作用域。调用 `foo($x)` 时可跳转到 `scopeFoo($query, $x)`，参数提示会隐藏 `$query`。`toBase()` 后按基础查询构造器推导。
- **集合与闭包**支持 `get()->keyBy(...)->get(...)`、`collect(...)->chunk(...)->each(...)`、查询条件和连接回调中的参数推导。
- **Facade** 识别 `@method static` 和 `getFacadeAccessor()` 直接返回的类名或服务键，也支持在 `getFacadeAccessor()` 中通过静态标记延迟注册服务并返回 `static::getContract()` 的写法。可补全并跳转到目标服务的公开方法。框架自身的声明依赖本机可解析的 Composer 依赖或 PHPDoc。
- **容器**支持 `app(Foo::class)`、`resolve(Foo::class)`、`app()->make('key')`、参数和属性注入。读取服务提供者的 `$bindings`、`$singletons`，以及 `register()` / `boot()` 中直接调用的 `$this->app->bind()`、`singleton()`、`scoped()`。多个提供者的静态绑定发生冲突时保留原类型。

服务器只分析 PHP 源码，不启动 Laravel，不访问数据库，也不推测数据库表结构。服务提供者的实际加载顺序、上下文绑定、动态注册的宏、复杂闭包和动态多态关联仍可能无法解析。

### PHPDoc 泛型和变量类型提示

- 根据 `@template T`、`@template T of Base` 和函数实参推导返回值。支持 `class-string<T>`、`array<K, T>`、`T[]`、嵌套容器和可空结果。函数悬停保留原签名和 PHPDoc，并在可推导时显示本次调用的返回类型。
- 从构造参数、`@extends` 和 `@implements` 传递对象类型，支持泛型属性、方法和 PHPDoc 虚拟成员。可在模板约束中的类名上按 F12。
- 例如 `@param Collection<int, User> $users` 可为 `$users->first()`、循环变量和常见集合回调提供 `User` 成员补全和跳转。支持同类型对象组成的小数组和 `collect()`。
- 局部变量悬停显示完整类型名。调用结果和 `foreach` 的值变量可显示简短行内提示，沿用 VS Code 的 `editor.inlayHints.enabled` 设置。
- 普通数组和 Laravel 集合的泛型主要追踪值类型。已知固定键的数组还可保留字段类型。数组字面量最多检查 16 项。模板实参冲突、动态类名或复杂类型表达式可能无法推导。暂不校验泛型协变和逆变规则。

### 泛型推导、代码片段和补全排序

- PHPDoc 支持 `iterable<TKey, TValue>`，可从数组、Laravel 集合和带 `@extends` 或 `@implements` 的具体子类继续推导模板实参。泛型参数冲突或越过分析预算时保留保守结果。
- 支持在 `array_map`、`array_filter`、`array_values`、集合的 `map`、`flatMap`、`firstWhere`、`reject` 和 `all` 等操作之间传递对象类型。例如 `$users->map(fn($u) => new Profile($u))->first()` 可补全 `Profile` 成员。闭包需要可识别的返回类型，多条返回路径需要一致。
- 在空白行输入 `fore`、`if`、`for`、`while`、`try`、`switch`、`function`，或在表达式位置输入 `fn`、`match`，选择片段并按 Tab 切换占位符。`foreach` 根据参数类型和附近变量名建议循环变量，插入后可以修改。
- 调用有多个必填形参的函数或方法时，提供可编辑的参数名占位符，省略可选参数。已有左括号时只补名称。客户端未声明片段支持时返回普通文本。
- 优先推荐精确匹配、当前类型成员、已导入的类和别名，以及当前位置之前最近使用的局部变量。降低魔术方法和废弃成员的优先级。类名冲突时避免插入重复的导入。VS Code 还会根据匹配分数、历史选择及片段设置调整显示顺序。

### 联合类型、交叉类型与分支推导

- 原生类型和 PHPDoc 中的 `A|B` 只补全两者都能访问的成员，`A&B` 可访问两者提供的成员。`(A&B)|C` 先合并交叉部分，再与 C 取共同成员。同名成员有多个声明时，F12 列出候选位置，避免直接重命名不确定的目标。
- 在 `instanceof`、取反、短路条件、三元表达式和 `match (true)` 中按当前路径缩小类型范围。结合提前返回、抛异常、循环内的 continue 和重新赋值，追踪后续可达路径。合并常见 if、switch 和 try/catch/finally 分支上的赋值。

### 循环、嵌套泛型与混合标量

- 在嵌套 `foreach`、`for`、`while` 和 `do…while` 中追踪变量的赋值。区分零次执行、继续迭代和提前跳出，处理常见的按引用遍历与 `$out[] = $item`。例如循环前是 A，循环中可能改为 B，退出后只推荐 A 和 B 共有的成员。
- 解析 `array<int, list<A|B>>`、`Collection<int, A|B>` 和 `list<array<string, mixed>>`，在数组下标、模板实参、集合回调和循环之间保留值类型。悬停按值类型显示嵌套层级，不展示数组键类型。
- 对 `User|false`、`User|string` 和 `int|string` 等类型，根据严格比较、`is_string`、`is_int`、`is_array`、`is_object` 等判断调整分支类型。命名空间里自定义的同名函数不作为内置类型判断。

### 多级循环、引用与数组结构

- 在嵌套循环和 `switch` 中根据 `break 2`、`continue 2` 等语句的层级合并退出与下一次迭代的类型。通过向前追踪上一轮的赋值处理变量轮换和对象链。递归依赖最多尝试五轮，类型仍然变化或用完分析预算时放弃推断。
- 跟踪局部引用、重新绑定和 `unset`。遇到 `if`、`switch` 或 `try/catch` 中的不同绑定，会分别跟踪后续写入，合并仍能到达当前位置的路径。例如 `$x` 可能引用 A 或 B 时，只提示两者共有的方法。最多保留 16 条绑定路径。
- 对普通函数、静态方法及可解析的实例方法，读取引用参数的 `@param-out`、`@phpstan-param-out` 或 `@psalm-param-out`。没有标注时，分析函数体中的直接赋值、参数复制、固定键写入和数组追加。支持按位置或名称传参。跨文件转发会按每层实参重新匹配参数，最多跟踪 12 层。遇到递归、动态调用或无法确定的接收者时，可能缺少提示。
- PHPDoc 支持多行 `array{user: User, items: list<array{id: int}>, note?: string}`、数字键和元组。也可从小型数组字面量和直接写入的固定键推导类型。在 `$row['']` 的引号内触发补全，悬停查看字段类型，访问对象成员时可用 F12 跳转。联合结构只推荐各分支共有的键。
- 数组键可以来自局部变量、类常量、三元表达式、分支或 `match`。若 `$key` 可能是 `'owner'` 或 `'editor'`，读取 `$row[$key]` 时会合并这两个字段的类型。单个结构最多解析 64 个字段。
- 对运行时传入的键，利用 `foreach`、`isset`、`array_key_exists`、严格相等或严格模式的 `in_array` 判断候选范围。同一个局部键写入后可以直接回读。缺少字段或无法确定键时，保守处理。
- 在循环中跟踪引用转绑、提前退出和继续迭代，最多尝试五轮。按引用遍历数组时会区分跳过的元素和写入的元素。若数组字面量的顺序可确定，还会跟踪循环结束后仍指向最后一个元素的引用。可用 `unset($item)` 解除绑定。

## Laravel 字符串键

在下列调用的字符串参数中使用补全、悬停、转到定义或查找引用。悬停显示键名和相对源文件位置。可从配置数组键、翻译键、路由名或视图文件开头反查调用。

| 调用 | 查找范围 |
| --- | --- |
| `env('APP_NAME')` | 优先使用根目录的 `.env`，找不到该键时查找 `.env.*` |
| `config('database.connections.mysql')` | `config/*.php` 返回数组中的静态键，支持嵌套层级 |
| `view('orders.detail')` | `resources/views/orders/detail.blade.php` 或普通 PHP 视图 |
| `__('messages.saved')`、`trans('messages.saved')` | `lang` 和 `resources/lang` 下的各语言 PHP 文件及 JSON 词条 |
| `route('admin.orders')` | 路由的 `->name()` 和 `as`，包括静态分组前缀 |

也支持常见的 `Config::get`、`View::make`、`Lang::get`、`Route::has`、`redirect()->route` 和 `to_route`。补全替换引号内的键，保留其余参数。多语言或重复声明会返回多个位置。未保存的 PHP 编辑会更新索引，环境和 JSON 文件在保存后刷新。

环境文件只提取键名及位置，不把值写入索引缓存或悬停。分析不会运行 PHP，不推断部署环境注入的变量、动态拼接的名称或运行时注册的资源。

## 代码导航与重构

### 声明、类型定义与代码结构

- 在方法调用上使用“转到声明”（`textDocument/declaration`）优先查看实现的接口方法，其次是最近的父类声明。普通定义跳转仍指向具体实现。
- “转到类型定义”（`textDocument/typeDefinition`）可查看变量、属性和调用结果的对象类型。联合类型和交叉类型可返回多个位置。标量或没有源码的内置类型可能没有跳转目标。
- 支持按块、数组、参数、注释、连续导入、`// region` 和 `// endregion` 折叠。智能选择按语法树从名称、表达式逐层扩大到所在代码块。

### 移动与重命名 PHP 文件

支持 `workspace/willRenameFiles` 的客户端在移动前请求编辑。以 Composer PSR-4 映射确定类型名和命名空间，处理文件、目录及同批多个移动。更新类声明、导入、可解析的类型引用和 PHPDoc 类型，保留显式别名。分组导入可能拆成单独的 `use` 语句。移动完成后通过 `workspace/didRenameFiles` 更新索引。

自动改写适用于名称与路径一致、单命名空间且单类型的 PHP 源文件。映射不明确、目标类型冲突、依赖目录和索引排除项不做自动改写。文件系统外部移动、任意字符串、动态拼接和未索引引用需要手动检查。

### PHP 格式化

- 支持整篇、选区和输入时格式化。整理代码块缩进、声明与语句换行、操作符和参数间距，保留已有空行及字符串、注释正文、Heredoc 和 Nowdoc 的内容。使用编辑器提供的缩进选项和文件的 LF 或 CRLF 换行风格。
- 选区只修改完全落在范围内的空白。启用 `editor.formatOnType` 后，分号与右花括号仅调整本行光标前的代码，换行只处理新空行的缩进。
- 跳过 Blade、混合模板和使用 `__halt_compiler` 的文件。存在语法错误时跳过整篇和选区格式化。内置规则不保证覆盖全部 PSR-12 或项目自定义规范。

### Code Lens、层级导航和语义高亮

大文件从 16 KiB 起按方法、函数或语句复用未变的语义标记。局部编辑后重新计算位置，参数或函数导入发生变化时重新分析受影响的片段。依赖外部模式赋值的正则调用会重新解析。

- **Code Lens** 在类、接口、Trait、枚举、函数和普通方法上方显示可解析的引用数。接口、抽象类和抽象方法还显示具体实现数。点击打开位置列表。仅按需解析可见项。方法会先筛选可能的成员访问，再核对调用对象。候选文件超过 64 个或统计超时（方法 600 毫秒，其他符号 300 毫秒）时显示“查找引用”，点击后执行完整查询。可用 `editor.codeLens` 控制显示。
- **调用层级** 在函数或方法上按 Shift+Alt+H 查看调用方，切换方向查看下游调用。同一个调用方中的多次调用合并显示，保留每处位置。支持跨文件、命名空间别名、实例调用、空安全调用、静态调用和可解析的构造函数。按有名函数和方法归组，文件顶层、动态分派、回调字符串及运行时注册可能缺失。
- **类型层级** 在类、接口、Trait、枚举或可推导类型的变量上执行“显示类型层级结构”。按直接关系逐层展开父类、接口、使用的 Trait 和工作区内已索引的子类型。
- **语义高亮** 区分命名空间、类型、方法、属性、函数、参数和变量。支持 `semanticTokens/full/delta`，客户端的结果编号失效时返回完整标记。在 PHP 注释中识别独立的 TODO、FIXME，忽略大小写。常见 `preg_*` 内置函数的静态模式可区分分隔符、转义、字符类、运算符与量词、分组和修饰符。动态插值和字符串拼接不会着色。颜色跟随主题，可通过 `editor.semanticHighlighting.enabled` 开启语义高亮。
- **索引排除** 在 VS Code 设置或 LSP 初始化参数 `indexExclude` 中配置。相对路径从工作区根目录算起，单独的名称匹配任意层级，支持 `*`、`?` 和整段 `**`。排除项同时作用于首次扫描、文件监听、Composer 按需加载和工作区诊断。打开排除文件仍可进行本地分析，其声明不会覆盖正式代码。设置数组会替换默认值，传 `[]` 可恢复扫描 `.scratch`，已有的内置排除和 vendor 开关独立生效。

```json
{
  "phplsp.indexExclude": ["**/.scratch/**", "app/Generated/**", "**/*.gen.php"]
}
```

### 重构和代码修复

以下快捷键采用 VS Code 的 Windows 默认键位。

- **重命名**（F2，`prepareRename` / `rename`）支持变量、参数、属性、方法、类型、函数和常量。会联动可解析的命名实参、接口方法和覆盖方法，保留显式导入别名。内置符号、依赖声明、非法名称和已检测到的命名冲突会被拒绝。
- **查找实现**（Ctrl+F12，`textDocument/implementation`）沿接口、继承和 Trait 关系查找具体类型或方法。同一方法被多个子类继承时只返回一次。默认跳过 `vendor` 时，在依赖源码里查找实现或子类型会按需扫描声明所在的 Composer 包，遵守索引排除配置。其他包中尚未索引的实现可能缺失。
- **快速修复**（Ctrl+.，`textDocument/codeAction`）可在未解析的类型名上选择要导入的类，移除单个未使用的导入，或移除报错的独立 `#[Override]`。
- **清理导入**（Shift+Alt+O，`source.organizeImports`）按命名空间清除未使用的类型、函数和常量导入，包括分组导入中的单项。批量修复范围见[工作区实时诊断和自动修复](#工作区实时诊断和自动修复)。存在语法错误时跳过清理，PHPDoc 中出现的名称和夹有注释的导入会保留。

重构请求可取消，编辑以 `WorkspaceEdit` 返回，由客户端应用。用 F2 重命名类不会移动 PSR-4 文件，请检查文件路径。动态调用、字符串引用和 PHPDoc 内的名称不会自动跟随重命名，建议先预览跨文件变更。

### PHP 重构

在可编辑的 PHP 文件中按 `Ctrl+.` 查看代码操作，或按 `Ctrl+Shift+R` 打开重构菜单。以下操作均需手动选择，不加入保存时修复。先修复当前文件的语法错误，等待工作区索引完成。

- **实现缺失方法**。光标放在类名上，选择 `Implement missing methods`。保留父类和 Trait 已提供的实现。生成的方法抛出 `LogicException`，请补全业务逻辑。签名冲突或默认值无法安全复制时跳过。
- **提取接口**。光标放在类名上提取本类声明的公开非魔术方法，或选中要提取的方法。新接口与类同目录、同命名空间，文件名为 `类名Interface.php`。原类追加 `implements`，不会覆盖同名文件。
- **提取函数**。在函数或方法内选中一个完整表达式或连续简单语句。自动传入所读变量，通过返回值带回赋值结果。生成 `extractedFunction` 或私有 `extractedMethod`，可用 F2 改名。复杂控制流和有引用风险的操作会受限。
- **构造属性提升**。在属性、构造参数或对应赋值处触发。要求构造函数开头直接赋值，属性与参数同名、类型一致。保留可见性和适用的 `readonly`，跳过带文档、特性或初始值的属性。
- **修复 PSR 命名**。在声明名上修正类型名、方法名或类常量，连同可解析的引用一起修改。标题包含 `rename file too` 时也会改同名 PHP 文件的名称。请复核文件路径大小写、字符串和动态引用。
- **生成 PHPDoc**。在函数、方法、属性或常量声明上生成参数、返回值或变量注释。无明确类型时使用 `mixed`，不覆盖已有 PHPDoc。

## 诊断与自动修复

### 变量、控制流与成员诊断

- 对赋值后没有读取的局部变量和不可达代码给出提示。连续不可达的语句只标记第一条。
- 对先读取后定义的变量、已知类型上找不到的方法和属性给出警告。识别闭包捕获、引用传参、解构赋值和常见的存在性检查。
- 对 Eloquent、Facade、Macroable、魔术方法和继承信息不完整的类型保守处理。动态调用可能漏报，分支分析也不能证明每条路径上变量都已赋值。跳过 Blade 模板。
- 打开和保存时检查当前文档。连续输入时立即更新文档和符号，停顿约 150 毫秒后在后台检查最新版本。工作区索引完成后自动补查已打开文档的成员。未打开文档由工作区诊断负责。

### 类型不匹配检查

| 警告代码 | 检查范围 |
|---|---|
| `php-argument-type-mismatch` | 函数、方法、构造器和已收录的 PHP 内置签名，包括命名参数和可变参数 |
| `php-return-type-mismatch` | 函数、方法、闭包、箭头函数的显式返回值，以及不符合声明的空返回、`void` 和 `never` 返回 |
| `php-property-type-mismatch` | 有原生类型声明的实例属性、静态属性和构造器提升属性，覆盖默认值、直接赋值和 `??=` |

- 按参数调用、返回或属性写入所在文件的 `strict_types` 设置检查标量转换。属性声明的默认值单独检查。支持可空类型、联合类型、交集类型及类和接口继承。
- 只在已知值与所有候选类型均不兼容时警告。PHPDoc、动态分派、解包参数和复杂控制流中的不确定类型可能漏报。生成器内部的 `return` 不与生成器声明类型比较。
- 跨文件参数和属性检查在工作区索引就绪后自动补查打开的文档。

### 方法重写与抽象方法实现

| 错误代码 | 检查范围 |
|---|---|
| `php-override-missing` | `#[Override]` 没有可重写的父类方法、接口方法或直接使用的 Trait 抽象方法 |
| `php-override-final` | 子类重写了父类的 `final` 方法 |
| `php-override-incompatible` | 缩小可见性、改变静态性、引用传递或返回方式、增加必填参数、丢失参数，或不兼容的参数和返回类型 |
| `php-abstract-method-missing` | 具体类或枚举缺少抽象类、接口或 Trait 要求的方法 |
| `php-abstract-method-invalid` | 抽象声明的修饰符、方法体或接口方法可见性不合法 |
| `php-abstract-instantiation` | 直接用 `new` 实例化已知的抽象类、接口或 Trait |

- 子方法可以放宽参数类型、缩小返回类型。检查依据原生声明，支持可空、联合、交集、`self`、`parent`、`static` 和 `never`。普通构造器和父类私有方法按 PHP 的例外规则处理。
- 父类和 Trait 提供的实际方法可以满足接口要求。PHPDoc 虚拟方法和 Laravel 动态转发不视为实现。签名错误优先标记当前方法，缺少实现时标记类名。
- 仅检查能够解析的声明。依赖缺失、语法不完整、复杂 Trait 别名或冲突选择可能导致漏报。内置接口只覆盖已收录的签名，不强制要求暂定返回类型。首次启动将重建索引缓存。

### PHP 废弃特性与正则表达式

| 诊断代码 | 级别 | 检查范围 |
|---|---|---|
| `php-deprecated` | 警告，带 LSP Deprecated 标记 | 按目标 PHP 8.0–8.4 版本检查常见废弃语法、内置函数、常量和调用方式，以及已解析的 `@deprecated` 和 PHP 8.4 `#[Deprecated]` 声明 |
| `php-invalid-regex` | 错误 | 检查 PHP 正则分隔符、转义、修饰符、PCRE2 编译错误。错误信息中的字节偏移相对于解码后的表达式主体 |

- 版本规则包括可选参数在必填参数之前、直接静态访问 Trait、向部分内置标量参数传入 `null`、创建动态属性、`${...}` 字符串插值、无参 `get_class()`、隐式可空参数和省略 CSV 转义参数等。首次启动会重建旧版索引缓存。
- 函数调用区分命名空间、导入别名和项目自定义函数。动态属性检查跳过允许动态属性的类、魔术访问器、已知 Laravel 动态类型和依赖不完整的类。类型推导有歧义时可能漏报。
- 支持 `preg_match`、`preg_match_all`、`preg_grep`、`preg_split`、`preg_replace`、`preg_filter`、`preg_replace_callback` 和 `preg_replace_callback_array`，包括命名参数、静态字符串拼接、模式数组、回调映射的键和同一代码块内紧邻的局部变量赋值。
- 使用 [go-regexp/pcre2](https://pkg.go.dev/github.com/go-regexp/pcre2) 在进程内编译模式，无需安装 PHP 或额外 DLL。不会执行匹配。跳过变量插值、运行时拼接和超过 32 KiB 的模式表达式。按目标版本处理 `n`、`r` 等差异，具体行为仍可能受部署环境的 PCRE2 版本影响。

### 工作区实时诊断和自动修复

客户端声明支持 `textDocument.diagnostic` 时，可通过 `textDocument/diagnostic` 拉取文档问题，通过 `workspace/diagnostic` 获取工作区扫描结果。后续请求携带结果编号时，未变化的文件返回 `unchanged`，问题消除后返回空列表。旧客户端使用 `textDocument/publishDiagnostics`。关闭工作区诊断后仍可拉取单个文档。

- VS Code 在打开含 `composer.json` 或 PHP 文件的工作区时启动。索引完成后会显示独立的诊断进度，期间可继续补全、跳转和搜索。将 `phplsp.workspaceDiagnostics` 设为 `false` 后扩展会自动重启，切回只检查打开的文档。其他 LSP 客户端可用 `initializationOptions.workspaceDiagnostics`。
- 默认使用最多两个后台任务扫描，复用索引文件清单，跳过 vendor、运行时缓存、Blade 模板、超过 2 MiB 的磁盘文件及索引排除目录。只有存在问题或需要清除旧提示的磁盘文件才会推送结果。打开文档优先使用编辑器内容和版本号，关闭后恢复磁盘结果。
- 输入停顿约 150 毫秒后检查当前文件。工作区变更合并约 250 毫秒后，按新旧声明名和继承关系复查候选文件。外部新增、修改、删除依赖客户端发送 `workspace/didChangeWatchedFiles`。动态分派、间接工厂和未索引的外部依赖可能漏掉关联文件。
- 重新启动时按工作区内容摘要、目标 PHP 版本、位置编码和 Composer 配置等复用本地诊断缓存。磁盘内容有变化或恢复的编辑器内容与磁盘不同，会重新后台扫描。
- `Ctrl+.` 可单独清理未使用导入、改写简单的 `${name}` 插值、显式标记可空参数，或只移除未使用的赋值并保留调用。最后一项可能改变返回对象的生命周期，仅提供单条操作。
- `source.fixAll.phplsp` 仅组合未使用导入、简单插值和安全的可空声明修复。语法不完整、复杂插值、部分复合类型和可能产生新参数顺序警告的情况会跳过。不会自动删除不可达代码、生成方法、推断正则意图或调整参数顺序。
- 在命令面板执行 **phplsp: Fix Selected Workspace Files**，从已有诊断中选择文件。扩展重新获取各文档的修复，确认后一次应用。文档版本变化时取消整批操作。命令不会主动保存文件，请留意编辑器自身的自动保存设置。

如需在手动保存 PHP 文件时应用安全修复，可在 VS Code 设置中合并以下配置。

```json
{
  "[php]": {
    "editor.codeActionsOnSave": {
      "source.fixAll.phplsp": "explicit"
    }
  }
}
```
