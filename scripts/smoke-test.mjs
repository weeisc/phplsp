import { spawn } from "child_process";
import fs from "fs";
import path from "path";
import { pathToFileURL, fileURLToPath } from "url";

const rootDir = path.resolve(path.dirname(fileURLToPath(import.meta.url)), "..");
const binPath = path.join(rootDir, "bin", process.platform === "win32" ? "phplsp.exe" : "phplsp");
const sampleDir = path.join(rootDir, "sample-php");
const ctrlPath = path.join(sampleDir, "src", "Http", "UserController.php");
const ctrlText = fs.readFileSync(ctrlPath, "utf8");
const ctrlURI = pathToFileURL(ctrlPath).href;
const rootURI = pathToFileURL(sampleDir).href;

const proc = spawn(binPath, ["--stdio"], { stdio: ["pipe", "pipe", "pipe"] });
let stderr = "";
proc.stderr.on("data", (d) => (stderr += d.toString()));

let buf = Buffer.alloc(0);
const pending = new Map();
const notifications = [];
let nextId = 1;

proc.stdout.on("data", (chunk) => {
  buf = Buffer.concat([buf, chunk]);
  while (true) {
    const headerEnd = buf.indexOf("\r\n\r\n");
    if (headerEnd < 0) break;
    const header = buf.subarray(0, headerEnd).toString("ascii");
    const m = header.match(/Content-Length:\s*(\d+)/i);
    if (!m) throw new Error(`Bad header: ${header}`);
    const len = Number(m[1]);
    const bodyStart = headerEnd + 4;
    if (buf.length < bodyStart + len) break;
    const body = buf.subarray(bodyStart, bodyStart + len).toString("utf8");
    buf = buf.subarray(bodyStart + len);
    const msg = JSON.parse(body);
    if (msg.id !== undefined && pending.has(msg.id)) {
      pending.get(msg.id)(msg);
      pending.delete(msg.id);
    } else {
      notifications.push(msg);
    }
  }
});

function send(obj) {
  const payload = Buffer.from(JSON.stringify(obj), "utf8");
  proc.stdin.write(`Content-Length: ${payload.length}\r\n\r\n`);
  proc.stdin.write(payload);
}

function request(method, params) {
  const id = nextId++;
  return new Promise((resolve, reject) => {
    const timer = setTimeout(() => reject(new Error(`Timeout waiting for ${method}`)), 5000);
    pending.set(id, (msg) => {
      clearTimeout(timer);
      if (msg.error) reject(new Error(`${method} error: ${JSON.stringify(msg.error)}`));
      else resolve(msg.result);
    });
    send({ jsonrpc: "2.0", id, method, params });
  });
}

function applyEdits(text, edits) {
  const starts = [0];
  for (const m of text.matchAll(/\n/g)) starts.push(m.index + 1);
  const offset = p => starts[p.line] + p.character;
  let limit = text.length;
  for (const { range, newText } of [...edits].sort((a, b) => offset(b.range.start) - offset(a.range.start))) {
    const start = offset(range.start), end = offset(range.end);
    assert(start <= end && end <= limit, "overlapping or invalid text edits");
    text = text.slice(0, start) + newText + text.slice(end);
    limit = start;
  }
  return text;
}

function assert(cond, msg) {
  if (!cond) {
    throw new Error(`ASSERT FAILED: ${msg}`);
  }
}

try {
  const manifest = JSON.parse(fs.readFileSync(path.join(rootDir, "editors/vscode/package.json"), "utf8"));
  assert(manifest.contributes.configurationDefaults?.["php.suggest.basic"] === false,
    "VS Code basic PHP suggestions must not mix global functions into member completion");
  assert(manifest.contributes.configurationDefaults?.["[php]"]?.["editor.wordBasedSuggestions"] === "off",
    "PHP member completion must not fall back to unrelated document words");

  // 1. initialize
  const initRes = await request("initialize", {
    rootUri: rootURI,
    initializationOptions: { indexProgress: true },
    capabilities: {},
  });
  assert(initRes.serverInfo?.name === "phplsp", "serverInfo.name should be phplsp");
  assert(initRes.capabilities?.completionProvider, "completionProvider missing");
  assert(initRes.capabilities?.signatureHelpProvider, "signatureHelpProvider missing");
  console.log("[OK] initialize:", initRes.serverInfo.name, initRes.serverInfo.version);

  send({ jsonrpc: "2.0", method: "initialized", params: {} });

  // 2. didOpen UserController.php
  send({
    jsonrpc: "2.0",
    method: "textDocument/didOpen",
    params: {
      textDocument: {
        uri: ctrlURI,
        languageId: "php",
        version: 1,
        text: ctrlText,
      },
    },
  });

  // 3. documentSymbol
  const docSyms = await request("textDocument/documentSymbol", {
    textDocument: { uri: ctrlURI },
  });
  assert(docSyms.length === 1 && docSyms[0].name === "App\\Http", `unexpected docSyms: ${JSON.stringify(docSyms)}`);
  console.log("[OK] documentSymbol:", docSyms[0].name, "->", docSyms[0].children[0].name);

  // Check diagnostics pushed for clean UserController.php
  const diagNotif = notifications.find((n) => n.method === "textDocument/publishDiagnostics");
  assert(diagNotif && diagNotif.params.diagnostics.length === 0, `expected 0 diagnostics, got ${JSON.stringify(diagNotif)}`);
  console.log("[OK] publishDiagnostics: 0 errors on valid sample-php");

  // 4. workspace/symbol
  const wsSyms = await request("workspace/symbol", { query: "greet" });
  assert(wsSyms.some((s) => s.name === "greet" && s.containerName === "App\\Models\\User"), `unexpected wsSyms: ${JSON.stringify(wsSyms)}`);
  console.log("[OK] workspace/symbol('greet'):", wsSyms.map((s) => s.containerName + "::" + s.name).join(", "));

  const lines = ctrlText.split(/\r?\n/);
  function findPos(needle, offset = 0) {
    for (let line = 0; line < lines.length; line++) {
      const col = lines[line].indexOf(needle);
      if (col >= 0) {
        return { line, character: col + offset };
      }
    }
    throw new Error(`Could not find ${JSON.stringify(needle)} in UserController.php`);
  }

  // 5. definition on `$user->greet`
  const greetPos = findPos("$user->greet(", 8);
  const defs = await request("textDocument/definition", {
    textDocument: { uri: ctrlURI },
    position: greetPos,
  });
  assert(defs && defs.length === 1 && defs[0].uri.toLowerCase().endsWith("/models/user.php"), `unexpected defs: ${JSON.stringify(defs)}`);
  console.log("[OK] definition($user->greet):", defs[0].uri, `line ${defs[0].range.start.line + 1}`);

  // 6. hover on `$user->greet`
  const hover = await request("textDocument/hover", {
    textDocument: { uri: ctrlURI },
    position: greetPos,
  });
  assert(hover && hover.contents.value.includes("Build a greeting message"), `unexpected hover: ${JSON.stringify(hover)}`);
  console.log("[OK] hover($user->greet): matched signature + PHPDoc");

  // 7. signatureHelp on `$user->greet(excited: true)`
  const sig = await request("textDocument/signatureHelp", {
    textDocument: { uri: ctrlURI },
    position: findPos("excited: true", 13),
  });
  assert(sig && sig.activeParameter === 1, `unexpected signatureHelp: ${JSON.stringify(sig)}`);
  console.log("[OK] signatureHelp(excited: true): activeParameter =", sig.activeParameter);

  // 8. completion on `Status::tryFrom`
  const comp = await request("textDocument/completion", {
    textDocument: { uri: ctrlURI },
    position: findPos("Status::tr", 10),
  });
  assert(comp.items.some((i) => i.label === "tryFrom"), `unexpected completion: ${JSON.stringify(comp.items)}`);
  console.log("[OK] completion(Status::tr):", comp.items.map((i) => i.label).join(", "));

  // 9. completion keeps existing arguments
  const guestComp = await request("textDocument/completion", {
    textDocument: { uri: ctrlURI },
    position: findPos("$user->guest", 12),
  });
  const guestItem = guestComp.items.find((i) => i.label === "guest");
  assert(guestItem && guestItem.insertText === "guest", `unexpected guest completion: ${JSON.stringify(guestItem)}`);
  console.log("[OK] completion($user->guest): insertText =", guestItem.insertText);

  // Clients without snippet support must never receive literal tab stops.
  const plain = await request("textDocument/completion", {
    textDocument: { uri: ctrlURI }, position: findPos("$user->guest", 7),
  });
  const plainGreet = plain.items.find((item) => item.label === "greet");
  assert(plainGreet && !plainGreet.insertText?.includes("$1"), "snippet sent to a plain-text client");

  // 10. Resolve the type returned by User::guest() across files.
  const nameRequest = { textDocument: { uri: ctrlURI }, position: findPos("$guest->name", 10) };
  const nameItems = await request("textDocument/completion", nameRequest);
  assert(nameItems.items.some((item) => item.label === "name"), "missing $guest->name completion");
  const nameDefs = await request("textDocument/definition", nameRequest);
  assert(nameDefs?.length === 1 && nameDefs[0].uri === defs[0].uri, "missing $guest->name definition");
  console.log("[OK] factory return type: $guest->name completion and definition");

  // 11. Start a reference search at the method declaration in User.php.
  const userURI = defs[0].uri;
  const userText = fs.readFileSync(fileURLToPath(userURI), "utf8");
  send({
    jsonrpc: "2.0", method: "textDocument/didOpen",
    params: { textDocument: { uri: userURI, languageId: "php", version: 1, text: userText } },
  });
  const refs = await request("textDocument/references", {
    textDocument: { uri: userURI }, position: defs[0].range.start, context: { includeDeclaration: false },
  });
  const callLines = lines.flatMap((line, i) => line.includes("$user->greet(") ? [i] : []);
  assert(refs?.length === 2 && callLines.every((line) => refs.some((ref) =>
    path.relative(ctrlPath, fileURLToPath(ref.uri)) === "" && ref.range.start.line === line
  )), `expected both greet calls, got ${JSON.stringify(refs)}`);
  console.log("[OK] references from User::greet declaration:", refs.length);

  // 12. Refactorings return edits without writing workspace files.
  const point = { textDocument: { uri: ctrlURI }, position: greetPos };
  const prepared = await request("textDocument/prepareRename", point);
  assert(prepared?.placeholder === "greet", "expected greet rename target");
  const renamed = await request("textDocument/rename", { ...point, newName: "welcome" });
  const edits = Object.values(renamed.changes).flat();
  assert(edits.length === 3 && edits.every(e => e.newText === "welcome"), "expected declaration and two calls");
  const afterUser = applyEdits(userText, renamed.changes[userURI]);
  const ctrlKey = Object.keys(renamed.changes).find(uri => path.relative(ctrlPath, fileURLToPath(uri)) === "");
  const afterCtrl = applyEdits(ctrlText, renamed.changes[ctrlKey]);
  assert(afterUser === userText.replace("function greet(", "function welcome("), "incorrect method declaration edit");
  assert(afterCtrl === ctrlText.replaceAll("->greet(", "->welcome("), "incorrect call edits");
  console.log("[OK] rename User::greet across two files");

  const modelLines = userText.split(/\r?\n/);
  const baseLine = modelLines.findIndex(l => l.includes("extends BaseEntity"));
  const impl = await request("textDocument/implementation", {
    textDocument: { uri: userURI },
    position: { line: baseLine, character: modelLines[baseLine].indexOf("BaseEntity") + 1 },
  });
  assert(impl.length === 1 && impl[0].uri === userURI, "expected User to implement BaseEntity");
  console.log("[OK] implementation BaseEntity -> User");

  const fixURI = pathToFileURL(path.join(sampleDir, "FixExample.php")).href;
  const fixText = "<?php\nnamespace Demo;\nuse App\\Models\\Status;\nfunction make(): User { return User::guest(); }\n";
  send({ jsonrpc: "2.0", method: "textDocument/didOpen",
    params: { textDocument: { uri: fixURI, languageId: "php", version: 1, text: fixText } } });
  const cursor = { line: 3, character: 18 };
  const actions = await request("textDocument/codeAction", {
    textDocument: { uri: fixURI }, range: { start: cursor, end: cursor }, context: { diagnostics: [] },
  });
  const cleanup = actions.find(a => a.kind === "source.organizeImports");
  const add = actions.find(a => a.kind === "quickfix" && a.title.includes("App\\Models\\User"));
  assert(cleanup?.edit.changes[fixURI]?.length === 1 && add?.edit.changes[fixURI]?.length === 1, "expected cleanup and import actions");
  const cleaned = applyEdits(fixText, cleanup.edit.changes[fixURI]);
  const imported = applyEdits(fixText, add.edit.changes[fixURI]);
  assert(cleaned === fixText.replace("use App\\Models\\Status;\n", ""), "incorrect import removal");
  assert(imported.includes("use App\\Models\\User;\nfunction make()"), "incorrect import insertion");
  const diag = notifications.find(n => n.params?.uri === fixURI && n.method === "textDocument/publishDiagnostics");
  assert(diag?.params.diagnostics.some(d => d.code === "php-unused-import"), "expected unused import diagnostic");
  console.log("[OK] missing import quick fix and unused import cleanup");

  const progress = notifications.filter(n => n.method === "phplsp/indexProgress").map(n => n.params);
  assert(progress[0]?.state === "scanning" && progress.at(-1)?.state === "ready", "missing indexing status");
  assert(progress.some(p => p.state === "indexing" && p.total > 0), "missing indexing progress");
  assert(progress.at(-1).processed === progress.at(-1).total, "incomplete indexing progress");
  console.log("[OK] workspace indexing progress");

  // 13. Laravel inference without a framework runtime or database.
  const laravelURI = pathToFileURL(path.join(sampleDir, "LaravelExample.php")).href;
  const laravelText = String.raw`<?php
namespace Demo;
class Article extends \Illuminate\Database\Eloquent\Model {
    protected $casts = ['published' => 'boolean'];
}
class Author extends \Illuminate\Database\Eloquent\Model {
    public function articles() { return $this->hasMany(Article::class); }
}
class Store { public function author(): Author { return new Author(); } }
class Provider extends \Illuminate\Support\ServiceProvider {
    public function register() { $this->app->singleton('store', Store::class); }
}
class Blog extends \Illuminate\Support\Facades\Facade {
    protected static function getFacadeAccessor() { return 'store'; }
}
Blog::author()->articles->first()->published;
app('store')->author()->articles()->first()->published;`;
  send({ jsonrpc: "2.0", method: "textDocument/didOpen",
    params: { textDocument: { uri: laravelURI, languageId: "php", version: 1, text: laravelText } } });
  const exampleLines = laravelText.split("\n");
  for (const line of [exampleLines.length - 2, exampleLines.length - 1]) {
    const position = { line, character: exampleLines[line].indexOf("published") + 2 };
    const params = { textDocument: { uri: laravelURI }, position };
    const items = await request("textDocument/completion", params);
    assert(items.items.some(i => i.label === "published"), "missing Eloquent cast completion");
    const hover = await request("textDocument/hover", params);
    assert(hover?.contents.value.includes("bool"), "missing cast hover");
    const locations = await request("textDocument/definition", params);
    assert(locations?.[0]?.range.start.line === 3, "wrong cast definition");
  }
  console.log("[OK] Laravel Facade, container, Eloquent relations and casts");

  // 14. shutdown + exit
  await request("shutdown", null);
  send({ jsonrpc: "2.0", method: "exit" });

  const exitCode = await new Promise((resolve) => proc.on("exit", resolve));
  assert(exitCode === 0, `expected exit code 0, got ${exitCode}`);
  console.log("[OK] shutdown/exit: code 0");
  console.log("\nServer stderr:\n" + stderr.trim());
} catch (err) {
  console.error(err);
  if (stderr) console.error("Server stderr:\n" + stderr);
  proc.kill();
  process.exit(1);
}
