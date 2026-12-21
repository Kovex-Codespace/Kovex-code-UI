"use strict";

const $ = (s) => document.querySelector(s);
const timeline = $("#timeline");

function addMessage(from, kind, text, time) {
  const div = document.createElement("div");
  div.className = "msg " + (kind || "agent");
  const meta = document.createElement("div");
  meta.className = "meta";
  meta.textContent = from + (time ? "  " + time : "");
  const body = document.createElement("div");
  body.className = "body";
  body.textContent = text;
  div.append(meta, body);
  timeline.append(div);
  div.scrollIntoView({ behavior: "smooth", block: "end" });
}

function agents() {
  return [...document.querySelectorAll(".agent")].map((el) => ({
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

function renderApproval(ap) {
  const box = $("#approval");
  box.innerHTML = "";
  if (!ap) return;
  const card = document.createElement("div");
  card.className = "approval-card";
  const h = document.createElement("h3");
  h.textContent = "承認カード: " + ap.path + (ap.exists ? "（上書き）" : "（新規作成）");
  card.append(h);
  if (ap.exists) {
    const oldLabel = document.createElement("div");
    oldLabel.className = "hint";
    oldLabel.textContent = "現在の内容:";
    const oldPre = document.createElement("pre");
    oldPre.textContent = ap.oldContent;
    card.append(oldLabel, oldPre);
  }
  const newLabel = document.createElement("div");
  newLabel.className = "hint";
  newLabel.textContent = "提案された内容:";
  const newPre = document.createElement("pre");
  newPre.textContent = ap.newContent;
  card.append(newLabel, newPre);

  const actions = document.createElement("div");
  actions.className = "approval-actions";
  const ok = document.createElement("button");
  ok.textContent = "承認して書き込む";
  const ng = document.createElement("button");
  ng.textContent = "却下する";
  ng.className = "reject";
  ok.onclick = () => decide(ap.id, true, box);
  ng.onclick = () => decide(ap.id, false, box);
  actions.append(ok, ng);
  card.append(actions);
  box.append(card);
  card.scrollIntoView({ behavior: "smooth", block: "end" });
}

async function decide(id, approve, box) {
  const res = await fetch("/api/approve", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ id, approve }),
  });
  const data = await res.json();
  box.innerHTML = "";
  addMessage("司令室", "system", data.message || data.error || "完了しました。");
  renderChanged(data.changedFiles);
}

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
    const res = await fetch("/api/run", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({
        task,
        budgetTokens: Number($("#budget").value),
        agents: agents(),
      }),
    });
    const data = await res.json();
    if (!res.ok) {
      addMessage("司令室", "system", data.error || "エラーが発生しました。");
      return;
    }
    for (const m of data.messages) addMessage(m.from, m.kind, m.text, m.time);
    $("#usage").textContent =
      "使用量（推定）: " + data.usageEstimate.toLocaleString() +
      " / " + data.budgetTokens.toLocaleString() + " トークン";
    renderChanged(data.changedFiles);
    renderApproval(data.approval);
  } catch (err) {
    addMessage("司令室", "system", "サーバーに接続できませんでした。");
  } finally {
    btn.disabled = false;
    btn.textContent = "会議を始める";
  }
});

(async () => {
  try {
    const res = await fetch("/api/status");
    const data = await res.json();
    $("#workspace").textContent = data.workspace;
    renderChanged(data.changedFiles);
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
})();
