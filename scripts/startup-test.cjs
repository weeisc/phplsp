// Run in an isolated VS Code extension test host, without opening an editor.
// PHPLSP_STARTUP_CASE is composer, plain or idle. Never call extension.activate():
// doing so would bypass the activation events under test.
const vscode = require("vscode");
const assert = require("node:assert/strict");
const { setTimeout: delay } = require("node:timers/promises");

async function waitFor(check, label, timeout = 30000) {
  const end = Date.now() + timeout;
  while (Date.now() < end) {
    if (check()) return;
    await delay(100);
  }
  throw Error("Timed out waiting for " + label);
}

exports.run = async () => {
  const mode = process.env.PHPLSP_STARTUP_CASE;
  assert(["composer", "plain", "idle"].includes(mode));
  const ext = vscode.extensions.getExtension("phplsp.phplsp-client");
  assert(ext, "Missing phplsp extension");
  const isPHP = doc => doc.languageId === "php" || /\.php$/i.test(doc.uri.path);
  let opened = vscode.workspace.textDocuments.filter(isPHP).length;
  const listener = vscode.workspace.onDidOpenTextDocument(doc => {
    if (isPHP(doc)) opened++;
  });
  const output = () => vscode.workspace.textDocuments
    .filter(doc => doc.uri.scheme === "output" && doc.uri.path.includes("phplsp"))
    .map(doc => doc.getText()).join("\n");
  try {
    await waitFor(() => ext.isActive, "automatic activation", 15000);
    await vscode.commands.executeCommand("phplsp.showOutput");
    await waitFor(() => output().includes("[phplsp]"), "phplsp output", 5000);
    if (mode === "idle") {
      assert.match(output(), /等待 PHP/);
      assert.doesNotMatch(output(), /启动原因|initialized|indexed/);
      assert.equal(opened, 0);
      // A real PHP document opened later must still start a dormant client.
      const file = vscode.Uri.file(process.env.PHPLSP_LATE_FILE);
      await vscode.window.showTextDocument(await vscode.workspace.openTextDocument(file));
      await vscode.commands.executeCommand("phplsp.showOutput");
      await waitFor(() => output().includes("initialized"), "late start");
      assert.match(output(), /启动原因.*PHP 文档/);
    } else {
      await waitFor(() => /indexed [1-9]\d* files/.test(output()), "completed index");
      assert.match(output(), mode === "composer" ? /启动原因.*composer\.json/ : /启动原因.*\*\.php/);
      assert.equal(opened, 0, "PHP document opened before indexing");
      const root = vscode.workspace.workspaceFolders[0].uri.fsPath;
      assert(output().replaceAll("\\\\", "\\").toLowerCase().includes(root.toLowerCase()), "wrong root");
    }
    await delay(400);
    assert.equal(output().match(/启动原因/g)?.length, 1);
    assert.equal(output().match(/\[phplsp\] initialized/g)?.length, 1);
    if (mode !== "idle") {
      assert.equal(output().match(/\[phplsp\] indexed/g)?.length, 1);
      assert.equal(opened, 0);
    }
    console.log("phplsp startup OK", mode, opened, output().split("\n").filter(line => /启动原因|initialized|indexed/.test(line)));
  } finally {
    listener.dispose();
  }
};
