"use strict";

const $ = (s) => document.querySelector(s);
const timeline = $("#timeline");
let sessionId = "";
let currentRepo = null; // {slug,name,...}
const api = (p) => "/api/r/" + encodeURIComponent(currentRepo.slug) + p;

function addMessage(from, kind, text, time, verb) {
  const div = document.createElement("div");
  div.className = "msg " + (kind || "agent");
  const meta = document.createElement("div");
  meta.className = "meta";
  meta.textContent = from + (time ? "  " + time : "");
  if (verb) {
    const v = document.createElement("span");
    v.className = "verb";
    v.textContent = verb;
    meta.append(v);
  }
  const body = document.createElement("div");
  body.className = "body";
  body.textContent = text;
  div.append(meta, body);
  timeline.append(div);
  div.scrollIntoView({ behavior: "smooth", block: "end" });
}

function agents() {
  return [...document.querySelectorAll("#team .agent")].map((el) => ({
    role: el.dataset.role,
    name: el.querySelector(".name").value.trim(),
    source: el.querySelector(".source").value,
    model: el.querySelector(".model").value.trim(),
    baseUrl: el.querySelector(".base").value.trim(),
    apiKey: el.querySelector(".key").value,
  }));
}

function renderChanged(files) {
  const ul = $("#changed");
  ul.innerHTML = "";
  if (!files || files.length === 0) {
    ul.innerHTML = '<li class="hint">まだありません</li>';
    return;
  }
  for (const f of files) {
    const li = document.createElement("li");
    li.textContent = f;
    ul.append(li);
  }
}

function renderGit(git) {
  const box = $("#git-status");
  const diff = $("#git-diff");
  if (!git || !git.isRepo) {
    box.textContent = "このリポジトリはGit管理されていません。";
    diff.hidden = true;
    return;
  }
  box.textContent =
    "ブランチ: " + (git.branch || "(不明)") +
    " / 変更: " + (git.changed && git.changed.length ? git.changed.join(", ") : "なし");
  const text = [git.stat, git.diff].filter(Boolean).join("\n");
  diff.hidden = !text;
  diff.textContent = text;
}

function handleResponse(data) {
  if (data.sessionId) sessionId = data.sessionId;
  for (const m of data.messages || []) addMessage(m.from, m.kind, m.text, m.time, m.verb);
  if (data.budgetTokens) {
    $("#usage").textContent =
      "使用量（推定）: " + (data.usageEstimate || 0).toLocaleString() +
      " / " + data.budgetTokens.toLocaleString() + " トークン";
  }
  renderChanged(data.changedFiles);
  if (data.git) renderGit(data.git);
  if (data.board) renderBoard(data.board);
  renderApproval(data.approval);
}

function renderApproval(ap) {
  const box = $("#approval");
  box.innerHTML = "";
  if (!ap) return;
  const card = document.createElement("div");
  card.className = "approval-card";
  const h = document.createElement("h3");
  h.textContent = ap.title;
  card.append(h);

  if (ap.body) {
    const pre = document.createElement("pre");
    pre.textContent = ap.body;
    card.append(pre);
  }
  for (const f of ap.files || []) {
    const label = document.createElement("div");
    label.className = "hint";
    label.textContent = f.path + (f.exists ? "（上書き）" : "（新規作成）");
    card.append(label);
    const pre = document.createElement("pre");
    for (const line of diffLines(f.exists ? f.oldContent : "", f.newContent)) {
      const span = document.createElement("span");
      span.className = line.startsWith("+") ? "diff-add" : line.startsWith("-") ? "diff-del" : "";
      span.textContent = line + "\n";
      pre.append(span);
    }
    card.append(pre);
  }

  const actions = document.createElement("div");
  actions.className = "approval-actions";
  const ok = document.createElement("button");
  ok.textContent =
    ap.type === "file" ? "承認してマージする" :
    ap.type === "command" ? "承認して実行する" :
    ap.type === "commit" ? "承認してコミットする" : "承認して実行する";
  const ng = document.createElement("button");
  ng.textContent = "却下する";
  ng.className = "reject";
  ok.onclick = () => decide(ap, true, box);
  ng.onclick = () => decide(ap, false, box);
  actions.append(ok, ng);
  card.append(actions);
  box.append(card);
  card.scrollIntoView({ behavior: "smooth", block: "end" });
}

async function decide(ap, approve, box) {
  box.innerHTML = "";
  try {
    const res = await fetch(api("/decide"), {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({
        sessionId: ap.sessionId || sessionId,
        approvalId: ap.id,
        approve,
        budgetTokens: Number($("#budget").value),
        verifyCommand: $("#verify-command").value.trim(),
        agents: agents(),
      }),
    });
    const data = await res.json();
    if (!res.ok) {
      addMessage("司令室", "system", data.error || "エラーが発生しました。");
      return;
    }
    handleResponse(data);
  } catch (err) {
    addMessage("司令室", "system", "サーバーに接続できませんでした（" + err.message + "）。");
  }
}

async function gitPropose(kind) {
  try {
    const res = await fetch(api("/git/propose"), {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ kind, message: "" }),
    });
    const data = await res.json();
    if (!res.ok) {
      addMessage("司令室", "system", data.error || "Git操作を提案できませんでした。");
      return;
    }
    handleResponse(data);
  } catch (err) {
    addMessage("司令室", "system", "サーバーに接続できませんでした（" + err.message + "）。");
  }
}

$("#git-refresh").addEventListener("click", async () => {
  const res = await fetch(api("/git/status"));
  renderGit(await res.json());
});
$("#git-commit").addEventListener("click", () => gitPropose("commit"));
$("#git-undo").addEventListener("click", () => gitPropose("undo"));
$("#git-discard").addEventListener("click", () => gitPropose("discard"));

$("#budget").addEventListener("input", (e) => {
  $("#budget-label").textContent = Number(e.target.value).toLocaleString() + " トークン";
});

$("#task-form").addEventListener("submit", async (e) => {
  e.preventDefault();
  const task = $("#task").value.trim();
  if (!task) return;
  const btn = $("#run");
  btn.disabled = true;
  btn.textContent = "会議中…";
  try {
    const res = await fetch(api("/run"), {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({
        task,
        budgetTokens: Number($("#budget").value),
        verifyCommand: $("#verify-command").value.trim(),
        agents: agents(),
      }),
    });
    const data = await res.json();
    if (!res.ok) {
      addMessage("司令室", "system", data.error || "エラーが発生しました。");
      return;
    }
    handleResponse(data);
  } catch (err) {
    addMessage("司令室", "system", "サーバーに接続できませんでした（" + err.message + "）。");
  } finally {
    btn.disabled = false;
    btn.textContent = "会議を始める";
  }
});

// ---------- リポジトリ（一覧・作成・選択） ----------
// 最初にユーザーがリポジトリを作り、エージェントはその中だけを操作する。

async function loadRepos() {
  const list = $("#repo-list");
  try {
    const res = await fetch("/api/repos");
    const data = await res.json();
    $("#repos-root").textContent = "管理フォルダ: " + data.root;
    list.innerHTML = "";
    if (!data.repos || data.repos.length === 0) {
      const empty = document.createElement("div");
      empty.className = "repo-empty";
      empty.textContent = "リポジトリはまだありません。下で最初のリポジトリを作ってください。";
      list.append(empty);
      return;
    }
    for (const repo of data.repos) list.append(repoCard(repo));
  } catch (err) {
    list.textContent = "リポジトリ一覧を確認できませんでした（" + err.message + "）。";
  }
}

function repoCard(repo) {
  const card = document.createElement("button");
  card.type = "button";
  card.className = "repo-card";
  const name = document.createElement("div");
  name.className = "repo-card-name";
  name.textContent = repo.name;
  const desc = document.createElement("div");
  desc.className = "repo-card-desc";
  desc.textContent = repo.description || "説明はまだありません";
  const meta = document.createElement("div");
  meta.className = "repo-card-meta";
  meta.textContent =
    (repo.git ? "Git管理あり" : "Git管理なし") +
    " / Issue " + (repo.issueCount || 0) + "件（未完了 " + (repo.openCount || 0) + "件）" +
    (repo.imported ? " / 取り込み済みフォルダ" : "") +
    " / " + repo.path;
  card.append(name, desc, meta);
  card.onclick = () => enterRepo(repo);
  return card;
}

function applySettings(settings) {
  if (!settings) return;
  for (const a of settings.agents || []) {
    const el = document.querySelector('#team .agent[data-role="' + a.role + '"]');
    if (!el) continue;
    if (a.name) el.querySelector(".name").value = a.name;
    if (a.source) el.querySelector(".source").value = a.source;
    el.querySelector(".model").value = a.model || "";
    el.querySelector(".base").value = a.baseUrl || "";
    el.querySelector(".key").value = ""; // キーは保存しないので毎回入力
    updateAgentFields(el);
  }
  if (settings.budgetTokens) {
    $("#budget").value = settings.budgetTokens;
    $("#budget-label").textContent =
      Number(settings.budgetTokens).toLocaleString() + " トークン";
  }
  $("#verify-command").value = settings.verifyCommand || "";
}

async function enterRepo(repo) {
  currentRepo = repo;
  sessionId = "";
  $("#repos-view").hidden = true;
  $("#room").hidden = false;
  $("#back-to-repos").hidden = false;
  timeline.innerHTML = "";
  $("#approval").innerHTML = "";
  $("#board-detail").innerHTML = "";
  switchTab(false);
  addMessage("司令室", "system",
    "リポジトリ「" + repo.name + "」の司令室です。左でチームを編成して、下にタスクを書いてください。\n" +
    "計画・実装・検証の3体が会議し、書き込み・検証実行・コミットは必ずあなたの承認後に行います。" +
    "エージェントはこのリポジトリの中だけを操作します。");
  try {
    const res = await fetch(api("/status"));
    const data = await res.json();
    if (data.repo) currentRepo = data.repo;
    $("#repo-name").textContent = currentRepo.name +
      (currentRepo.description ? " — " + currentRepo.description : "");
    $("#repo-desc").value = currentRepo.description || "";
    $("#repo-rules").value = currentRepo.instructions || "";
    $("#workspace").textContent = data.workspace;
    applySettings(data.settings);
    renderChanged(data.changedFiles);
    renderGit(data.git);
    if (data.board) renderBoard(data.board);
    if (data.ollama.available) {
      $("#ollama").textContent = data.ollama.models.length
        ? "Ollama検出: " + data.ollama.models.join(", ")
        : "Ollama検出（モデル未取得）";
    } else {
      $("#ollama").textContent = "Ollamaは見つかりませんでした（ローカルAIを使う場合はOllamaを起動してください）";
    }
  } catch (err) {
    $("#ollama").textContent = "状態を確認できませんでした。";
  }
}

$("#back-to-repos").addEventListener("click", () => {
  currentRepo = null;
  sessionId = "";
  $("#room").hidden = true;
  $("#back-to-repos").hidden = true;
  $("#repos-view").hidden = false;
  loadRepos();
});

$("#create-repo-form").addEventListener("submit", async (e) => {
  e.preventDefault();
  const errBox = $("#create-repo-error");
  errBox.textContent = "";
  try {
    const res = await fetch("/api/repos/create", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({
        name: $("#new-repo-name").value.trim(),
        description: $("#new-repo-desc").value.trim(),
        instructions: $("#new-repo-rules").value.trim(),
        gitInit: $("#new-repo-git").checked,
      }),
    });
    const data = await res.json();
    if (!res.ok) {
      errBox.textContent = data.error || "作成できませんでした。";
      return;
    }
    $("#new-repo-name").value = "";
    $("#new-repo-desc").value = "";
    $("#new-repo-rules").value = "";
    await enterRepo(data.repo);
    if (data.note) addMessage("司令室", "system", data.note);
  } catch (err) {
    errBox.textContent = "サーバーに接続できませんでした（" + err.message + "）。";
  }
});

$("#import-repo-form").addEventListener("submit", async (e) => {
  e.preventDefault();
  const errBox = $("#import-repo-error");
  errBox.textContent = "";
  try {
    const res = await fetch("/api/repos/import", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({
        path: $("#import-repo-path").value.trim(),
        name: $("#import-repo-name").value.trim(),
      }),
    });
    const data = await res.json();
    if (!res.ok) {
      errBox.textContent = data.error || "取り込めませんでした。";
      return;
    }
    $("#import-repo-path").value = "";
    $("#import-repo-name").value = "";
    await enterRepo(data.repo);
  } catch (err) {
    errBox.textContent = "サーバーに接続できませんでした（" + err.message + "）。";
  }
});

$("#repo-save").addEventListener("click", async () => {
  if (!currentRepo) return;
  const note = $("#repo-save-note");
  try {
    const res = await fetch(api("/update"), {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({
        name: currentRepo.name,
        description: $("#repo-desc").value.trim(),
        instructions: $("#repo-rules").value.trim(),
      }),
    });
    const data = await res.json();
    if (!res.ok) {
      note.textContent = data.error || "保存できませんでした。";
      return;
    }
    currentRepo = data.repo;
    $("#repo-name").textContent = currentRepo.name +
      (currentRepo.description ? " — " + currentRepo.description : "");
    note.textContent = "保存しました。ルールはAGENTS.mdにも書かれ、次の会議から文脈に入ります。";
  } catch (err) {
    note.textContent = "サーバーに接続できませんでした（" + err.message + "）。";
  }
});

loadRepos();


// ---------- プチGitHub: Projectボード ----------
let boardState = null;
const COLUMNS = [
  ["todo", "To do"], ["in_progress", "In progress"],
  ["review", "Review"], ["done", "Done"],
];

function diffLines(oldText, newText) {
  const a = oldText ? oldText.split("\n") : [];
  const b = newText ? newText.split("\n") : [];
  if (a.length > 400 || b.length > 400) {
    return [...a.map((l) => "- " + l), ...b.map((l) => "+ " + l)];
  }
  const dp = Array.from({ length: a.length + 1 }, () => new Array(b.length + 1).fill(0));
  for (let i = a.length - 1; i >= 0; i--)
    for (let j = b.length - 1; j >= 0; j--)
      dp[i][j] = a[i] === b[j] ? dp[i + 1][j + 1] + 1 : Math.max(dp[i + 1][j], dp[i][j + 1]);
  const out = [];
  let i = 0, j = 0;
  while (i < a.length && j < b.length) {
    if (a[i] === b[j]) { out.push("  " + a[i]); i++; j++; }
    else if (dp[i + 1][j] >= dp[i][j + 1]) { out.push("- " + a[i]); i++; }
    else { out.push("+ " + b[j]); j++; }
  }
  while (i < a.length) out.push("- " + a[i++]);
  while (j < b.length) out.push("+ " + b[j++]);
  return out;
}

function renderBoard(board) {
  boardState = board;
  const cols = $("#board-cols");
  cols.innerHTML = "";
  for (const [status, label] of COLUMNS) {
    const col = document.createElement("div");
    col.className = "board-col";
    const h = document.createElement("h4");
    h.textContent = label;
    col.append(h);
    for (const is of board.issues || []) {
      if (is.status !== status) continue;
      col.append(boardCard("Issue #" + is.id, is.title,
        is.assignee ? "担当: " + is.assignee : "", () => showIssue(is.id)));
    }
    for (const pr of board.pullRequests || []) {
      const prStatus = pr.status === "open" ? "review" : pr.status === "merged" ? "done" : null;
      if (prStatus !== status) continue;
      col.append(boardCard("PR #" + pr.id, pr.title,
        pr.author + " が提案した", () => showPR(pr.id)));
    }
    if (col.querySelectorAll(".board-card").length === 0) {
      const empty = document.createElement("div");
      empty.className = "empty";
      empty.textContent = "まだありません";
      col.append(empty);
    }
    cols.append(col);
  }
}

function boardCard(kind, title, sub, onclick) {
  const card = document.createElement("div");
  card.className = "board-card";
  const k = document.createElement("div");
  k.className = "kind";
  k.textContent = kind;
  const t = document.createElement("div");
  t.textContent = title;
  const a = document.createElement("div");
  a.className = "assignee";
  a.textContent = sub;
  card.append(k, t, a);
  card.onclick = onclick;
  return card;
}

function detailBox(title) {
  const box = $("#board-detail");
  box.innerHTML = "";
  const wrap = document.createElement("div");
  wrap.className = "msg meeting";
  const meta = document.createElement("div");
  meta.className = "meta";
  meta.textContent = title;
  const body = document.createElement("div");
  body.className = "body";
  wrap.append(meta, body);
  box.append(wrap);
  return body;
}

function commentLines(comments) {
  return (comments || []).map((c) =>
    c.author + " が「" + c.verb + "」: " + c.text).join("\n\n");
}

function showIssue(id) {
  if (!boardState) return;
  const is = (boardState.issues || []).find((x) => x.id === id);
  if (!is) return;
  const disc = (boardState.discussions || []).find((d) => d.issueId === id);
  let text = "状態: " + is.status + (is.assignee ? " / 担当: " + is.assignee : "") +
    "\n\n" + is.body + "\n\n--- コメント ---\n" + commentLines(is.comments);
  if (disc) {
    text += "\n\n--- 会議（Discussion）---\n" + commentLines(disc.comments);
    if (disc.decision) text += "\n\n決定: " + disc.decision;
  }
  detailBox("Issue #" + is.id + " " + is.title).textContent = text;
}

function showPR(id) {
  if (!boardState) return;
  const pr = (boardState.pullRequests || []).find((x) => x.id === id);
  if (!pr) return;
  let text = "状態: " + pr.status + " / " + pr.author + " が提案した（Issue #" + pr.issueId + "）";
  for (const f of pr.files || []) {
    text += "\n\n" + f.path + "\n" +
      diffLines(f.exists ? f.oldContent : "", f.newContent).join("\n");
  }
  text += "\n\n--- レビュー ---\n" + commentLines(pr.reviews);
  detailBox("Pull Request #" + pr.id + " " + pr.title).textContent = text;
}

function switchTab(board) {
  $("#board").hidden = !board;
  $("#timeline").hidden = board;
  $("#task-form").hidden = board;
  $("#tab-board").classList.toggle("active", board);
  $("#tab-timeline").classList.toggle("active", !board);
}
$("#tab-board").addEventListener("click", () => switchTab(true));
$("#tab-timeline").addEventListener("click", () => switchTab(false));

$("#issue-form").addEventListener("submit", async (e) => {
  e.preventDefault();
  const title = $("#issue-title").value.trim();
  if (!title) return;
  $("#issue-title").value = "";
  const res = await fetch(api("/issues"), {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ title, body: title, assignee: "" }),
  });
  const data = await res.json();
  if (res.ok) handleResponse(data);
});

// ---------- モデルソースに応じて入力欄を出し分ける ----------
function updateAgentFields(el) {
  const src = el.querySelector(".source").value;
  const show = {
    demo:       { model: false, base: false, key: false },
    anthropic:  { model: true,  base: false, key: true },
    openai:     { model: true,  base: false, key: true },
    gemini:     { model: true,  base: false, key: true },
    compatible: { model: true,  base: true,  key: true },
    local:      { model: true,  base: true,  key: false },
  }[src] || { model: true, base: true, key: true };
  el.querySelector(".field-model").hidden = !show.model;
  el.querySelector(".field-base").hidden = !show.base;
  el.querySelector(".field-key").hidden = !show.key;
}
for (const el of document.querySelectorAll("#team .agent")) {
  el.querySelector(".source").addEventListener("change", () => updateAgentFields(el));
  updateAgentFields(el);
}
