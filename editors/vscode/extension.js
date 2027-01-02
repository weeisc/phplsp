const path = require("path");
const fs = require("fs");
const vscode = require("vscode");

let client;
let fileWatcher;
let lifecycle = Promise.resolve();
let outputChannel;
let indexStatus;
let progressSubscription;
let diagnosticSubscription;
let indexSummary;

function updateDiagnosticStatus({ state, total, processed, cached, elapsedMs }) {
  if (state === "ready") {
    indexStatus.text = `$(check) PHP 已就绪 · ${indexSummary.files} 个文件`;
    indexStatus.tooltip = `${indexSummary.tooltip}\n工作区诊断完成 · ${processed} 个文件 · ${cached ? "缓存命中 · " : ""}${(elapsedMs / 1000).toFixed(2)} 秒`;
  } else {
    indexStatus.text = `$(sync~spin) PHP 诊断 ${processed}/${total}`;
    indexStatus.tooltip = `${indexSummary.tooltip}\n正在后台检查工作区，补全和跳转可用`;
  }
}

function updateIndexStatus({ state, total, processed, files, cached, elapsedMs }) {
  if (state === "ready") {
    indexStatus.text = `$(check) PHP 已就绪 · ${files} 个文件`;
    indexStatus.tooltip = `phplsp 已索引 ${files} 个文件，缓存命中 ${cached} 个，耗时 ${(elapsedMs / 1000).toFixed(2)} 秒`;
    indexSummary = { files, tooltip: indexStatus.tooltip };
  } else if (state === "indexing" && total > 0) {
    const percent = Math.floor(processed * 100 / total);
    indexStatus.text = `$(sync~spin) PHP 索引 ${percent}% (${processed}/${total})`;
    indexStatus.tooltip = `phplsp 正在索引，缓存命中 ${cached} 个文件`;
  } else {
    indexStatus.text = "$(sync~spin) PHP 正在扫描文件";
    indexStatus.tooltip = "phplsp 正在收集工作区 PHP 文件";
  }
  indexStatus.show();
}

function resolveServerPath(context) {
  const configured = vscode.workspace.getConfiguration("phplsp").get("serverPath", "").trim();
  if (configured) {
    return configured;
  }
  const binaryName = process.platform === "win32" ? "phplsp.exe" : "phplsp";
  if (context.extensionMode === vscode.ExtensionMode.Development) {
    return path.resolve(context.extensionPath, "..", "..", "bin", binaryName);
  }
  return context.asAbsolutePath(path.join("bin", binaryName));
}

function buildInitializationOptions() {
  const cfg = vscode.workspace.getConfiguration("phplsp");
  const opts = { indexProgress: true };
  const phpVersion = cfg.get("phpVersion", "").trim();
  if (phpVersion) {
    opts.phpVersion = phpVersion;
  }
  opts.indexVendor = Boolean(cfg.get("indexVendor", false));
  opts.indexExclude = cfg.get("indexExclude", ["**/.scratch/**"]);
  opts.workspaceDiagnostics = cfg.get("workspaceDiagnostics", true);
  return opts;
}

// VS Code otherwise creates an empty file and leaves the interface text
// in a hidden, dirty editor. Keep creation and class changes in one edit.
async function provideCodeActions(document, range, context, token, next) {
  const actions = await next(document, range, context, token);
  for (const action of actions || []) {
    if (action.kind?.value !== "refactor.extract.interface" || !action.edit) continue;
    const entries = action.edit.entries();
    const destination = entries.find(([uri]) => uri.toString() !== document.uri.toString());
    if (entries.length !== 2 || !destination) continue;
    const [uri, edits] = destination;
    if (edits.length !== 1 || !edits[0].range.isEmpty || !edits[0].newText.startsWith("<?php")) continue;
    const edit = new vscode.WorkspaceEdit();
    edit.createFile(uri, { overwrite: false, contents: Buffer.from(edits[0].newText, "utf8") });
    edit.set(document.uri, action.edit.get(document.uri));
    action.edit = edit;
  }
  return actions;
}

async function startClient(context, reason) {
  outputChannel.appendLine(`[phplsp] 启动原因 · ${reason} · 已打开 PHP 文档 ${vscode.workspace.textDocuments.filter(isPHP).length} 个`);
  const serverPath = resolveServerPath(context);
  if (!path.isAbsolute(serverPath) || !fs.statSync(serverPath, { throwIfNoEntry: false })?.isFile()) {
    outputChannel.appendLine(`[phplsp] 启动失败 · 找不到服务器 ${serverPath}`);
    vscode.window.showErrorMessage(`找不到 phplsp 服务器 ${serverPath}。请检查 phplsp.serverPath 或重新安装扩展。`);
    return false;
  }

  const { LanguageClient, TransportKind } = require("vscode-languageclient/node");
  const serverOptions = {
    command: serverPath,
    transport: TransportKind.stdio,
  };

  fileWatcher = vscode.workspace.createFileSystemWatcher("**/{*.php,.env,.env.*,lang/*.json}");
  const clientOptions = {
    middleware: { provideCodeActions },
    documentSelector: [{ scheme: "file", language: "php" }],
    outputChannel,
    traceOutputChannel: outputChannel,
    initializationOptions: buildInitializationOptions(),
    synchronize: {
      fileEvents: fileWatcher,
    },
  };

  client = new LanguageClient("phplsp", "PHP LSP (Go)", serverOptions, clientOptions);
  progressSubscription = client.onNotification("phplsp/indexProgress", updateIndexStatus);
  diagnosticSubscription = client.onNotification("phplsp/diagnosticProgress", updateDiagnosticStatus);
  try {
    await client.start();
    const version = client.initializeResult?.serverInfo?.version || "unknown";
    outputChannel.appendLine(`[phplsp] 扩展 ${context.extension.packageJSON.version} · 服务器 ${version} · ${serverPath}`);
    return true;
  } catch (err) {
    await stopClient();
    outputChannel.appendLine(`[phplsp] 启动失败 · ${err}`);
    vscode.window.showErrorMessage("phplsp 启动失败，请执行 phplsp: Show Output 查看日志。");
    return false;
  }
}

async function stopClient() {
  if (!client) {
    return;
  }
  fileWatcher?.dispose();
  fileWatcher = undefined;
  progressSubscription?.dispose();
  progressSubscription = undefined;
  diagnosticSubscription?.dispose();
  diagnosticSubscription = undefined;
  indexStatus.hide();
  const active = client;
  client = undefined;
  try {
    if (typeof active.isRunning === "function" && active.isRunning()) {
      await active.stop();
    } else if (typeof active.dispose === "function") {
      await active.dispose();
    }
  } catch (err) {
    outputChannel.appendLine(`[phplsp-client] stop ignored: ${err}`);
  }
}

// Ask for edits on live buffers only. Never replay stored diagnostic ranges.
async function fixWorkspace() {
  const items = [];
  for (const [uri, diagnostics] of vscode.languages.getDiagnostics()) {
    if (uri.scheme !== "file" || !vscode.workspace.getWorkspaceFolder(uri) ||
        /\/(vendor|node_modules|storage\/(framework|logs))\/|\.blade\.php$/i.test(uri.path)) continue;
    const count = diagnostics.filter(d => {
      const code = d.code?.value ?? d.code;
      return d.source === "phplsp" && (code === "php-unused-import" ||
        (code === "php-deprecated" && /^(Implicitly nullable|The \$\{)/.test(d.message)));
    }).length;
    if (count) items.push({ label: vscode.workspace.asRelativePath(uri), description: `${count} 条候选提示`, uri });
  }
  if (!items.length) {
    vscode.window.showInformationMessage("phplsp 暂未发现可批量修复的诊断。");
    return;
  }
  const selected = await vscode.window.showQuickPick(items.sort((a, b) => a.label.localeCompare(b.label)), {
    canPickMany: true, title: "选择要修复的文件", placeHolder: "清理未使用的导入并修复安全的 PHP 版本问题，不自动保存",
  });
  if (!selected?.length) return;

  await vscode.window.withProgress({ location: vscode.ProgressLocation.Notification,
    title: "phplsp 正在检查修复", cancellable: true }, async (progress, token) => {
    const combined = new vscode.WorkspaceEdit();
    const versions = new Map();
    for (const { uri, label } of selected) {
      if (token.isCancellationRequested) return;
      progress.report({ message: label, increment: 100 / selected.length });
      const doc = await vscode.workspace.openTextDocument(uri);
      const version = doc.version;
      const actions = await vscode.commands.executeCommand("vscode.executeCodeActionProvider",
        uri, new vscode.Range(0, 0, 0, 0), "source.fixAll.phplsp");
      const action = actions?.find(a => a.kind?.value === "source.fixAll.phplsp");
      const edits = action?.edit?.get(uri);
      if (!edits?.length) continue;
      versions.set(doc, version);
      combined.set(uri, edits);
    }
    if (token.isCancellationRequested) return;
    if (!versions.size) {
      vscode.window.showInformationMessage("phplsp 没有可安全应用的修复。");
      return;
    }
    const confirm = await vscode.window.showWarningMessage(
      `将修改 ${versions.size} 个文件。请检查修改后再保存。`, { modal: true }, "应用修复");
    if (!confirm || token.isCancellationRequested) return;
    for (const [doc, version] of versions) {
      if (doc.isClosed || doc.version !== version) {
        vscode.window.showWarningMessage("文件已改变，已取消全部修复，请重新检查。");
        return;
      }
    }
    if (!await vscode.workspace.applyEdit(combined)) {
      vscode.window.showErrorMessage("phplsp 无法应用修复，请检查文件状态。");
    }
  });
}

// A document may open while the startup probe is still running.
function ensureClient(context, reason, restart = false) {
  lifecycle = lifecycle.then(async () => {
    if (client && !restart) return true;
    if (restart) await stopClient();
    return startClient(context, reason);
  });
  return lifecycle;
}

function isPHP(doc) {
  return doc.uri.scheme === "file" && doc.languageId === "php";
}

// VS Code does not pass the activation event to activate(). Log the evidence
// for starting the server, without guessing which event fired first.
async function startupReason() {
  if (vscode.workspace.textDocuments.some(isPHP)) return "已打开 PHP 文档";
  const folders = vscode.workspace.workspaceFolders || [];
  if (!folders.length) return;
  for (const { uri } of folders) {
    const manifest = path.join(uri.fsPath, "composer.json");
    const stat = await fs.promises.stat(manifest).catch(() => undefined);
    if (stat?.isFile()) return "工作区根目录存在 composer.json";
  }
  const exclude = vscode.workspace.getConfiguration("phplsp").get("indexVendor", false)
    ? "**/{.git,.idea,.vscode,node_modules}/**"
    : "**/{.git,.idea,.vscode,node_modules,vendor}/**";
  const files = await vscode.workspace.findFiles("**/*.php", exclude, 1);
  if (files.length) return "工作区匹配 **/*.php";
}

async function autoStart(context) {
  const reason = await startupReason().catch(err => {
    outputChannel.appendLine(`[phplsp] 工作区检测失败 · ${err}`);
  });
  if (reason) await ensureClient(context, reason);
  else if (!client) outputChannel.appendLine("[phplsp] 暂不启动服务器，等待 PHP 文档");
}

async function showLocations(uri, position, matches) {
  if (!client) return;
  const active = client;
  if (matches == null) {
    matches = await active.sendRequest("textDocument/references", {
      textDocument: { uri }, position, context: { includeDeclaration: false },
    });
  }
  if (active !== client || !matches?.length) return;
  const converter = active.protocol2CodeConverter;
  return vscode.commands.executeCommand(
    "editor.action.showReferences", vscode.Uri.parse(uri),
    converter.asPosition(position), matches.map(loc => converter.asLocation(loc))
  );
}

// Ask about saved keys by URI and position only. Never synchronize .env
// contents as a PHP document or enable PHP diagnostics for translation JSON.
const keyFiles = [{ scheme: "file", pattern: "**/{.env,.env.*,lang/*.json}" }];
async function keyRequest(method, doc, position, context, token) {
  const active = client;
  if (!active?.isRunning() || doc.isDirty) return;
  const result = await active.sendRequest("textDocument/" + method, {
    textDocument: { uri: doc.uri.toString() }, position, context,
  }, token);
  if (!result) return;
  const converter = active.protocol2CodeConverter;
  return method === "hover" ? converter.asHover(result) : result.map(loc => converter.asLocation(loc));
}

async function activate(context) {
  outputChannel = vscode.window.createOutputChannel("phplsp");
  indexStatus = vscode.window.createStatusBarItem("phplsp.index", vscode.StatusBarAlignment.Right, 100);
  indexStatus.name = "PHP 工作区索引";
  indexStatus.command = "phplsp.showOutput";
  context.subscriptions.push(outputChannel, indexStatus);

  context.subscriptions.push(
    vscode.languages.registerReferenceProvider(keyFiles, {
      provideReferences: (doc, pos, context, token) => keyRequest("references", doc, pos, context, token),
    }),
    vscode.languages.registerHoverProvider(keyFiles, {
      provideHover: (doc, pos, token) => keyRequest("hover", doc, pos, undefined, token),
    }),
    vscode.commands.registerCommand("phplsp.showLocations", showLocations),
    vscode.commands.registerCommand("phplsp.fixWorkspace", fixWorkspace),
    vscode.commands.registerCommand("phplsp.showOutput", () => outputChannel.show(true)),
    vscode.commands.registerCommand("phplsp.restart", async () => {
      if (await ensureClient(context, "手动重启", true)) {
        vscode.window.showInformationMessage("phplsp 已重启。");
      }
    }),
    vscode.workspace.onDidOpenTextDocument(doc => {
      if (!client && isPHP(doc)) return ensureClient(context, "打开 PHP 文档");
    }),
    vscode.workspace.onDidChangeConfiguration(event => {
      if (["phpVersion", "workspaceDiagnostics", "indexVendor", "indexExclude", "serverPath"].some(
        key => event.affectsConfiguration(`phplsp.${key}`)
      )) {
        return client ? ensureClient(context, "扩展配置变更", true) : autoStart(context);
      }
    })
  );

  await autoStart(context);
}

async function deactivate() {
  await lifecycle;
  await stopClient();
}

module.exports = { activate, deactivate };
