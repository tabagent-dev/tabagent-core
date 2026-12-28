#!/usr/bin/env node
// Minimal domain-neutral NDJSON JSON-RPC bridge around the official Claude
// Agent SDK. The Go driver launches this script with Node.js and communicates
// strictly through JSON-RPC frames on stdin and stdout.

import { createRequire } from "node:module";
import { pathToFileURL } from "node:url";
import { createInterface } from "node:readline";

const require = createRequire(import.meta.url);
const sdkPath = process.argv[2] || "";
const cliBinary = process.argv[3] || "";

const sessions = new Map();
const sessionOrder = [];
const pendingApprovals = new Map();
const pendingQuestions = new Map();
const globalSettings = { model: "", effort: "" };
let nextSession = 0;
let nextRequest = 0;
let sdkModule = null;

function send(frame) {
  process.stdout.write(JSON.stringify(frame) + "\n");
}

function sendResult(id, result) {
  send({ jsonrpc: "2.0", id, result: result === undefined ? null : result });
}

function sendError(id, code, message) {
  send({ jsonrpc: "2.0", id, error: { code, message } });
}

function notify(method, params) {
  send({ jsonrpc: "2.0", method, params: params || {} });
}

function emitEvent(eventType, payload) {
  notify("event/" + eventType, payload);
}

async function loadSdk() {
  if (sdkModule) {
    return sdkModule;
  }
  if (!sdkPath) {
    throw new Error("SDKPath is required for the Node.js bridge");
  }
  const resolved = require.resolve(sdkPath);
  sdkModule = await import(pathToFileURL(resolved).href);
  return sdkModule;
}

function sessionSnapshot(session) {
  return {
    sessionId: session.id,
    workDir: session.workDir,
    model: session.model,
    effort: session.effort,
    metadata: session.metadata,
  };
}

function getOrCreateSession(sessionId, workDir) {
  let session = sessions.get(sessionId);
  if (session) {
    if (workDir) {
      session.workDir = workDir;
    }
    return session;
  }
  session = {
    id: sessionId,
    workDir: workDir || process.cwd(),
    model: globalSettings.model || "",
    effort: globalSettings.effort || "",
    metadata: {},
    resumeId: "",
    turns: [],
    activeTurns: new Map(),
  };
  sessions.set(sessionId, session);
  sessionOrder.push(sessionId);
  return session;
}

function createSession(params) {
  nextSession += 1;
  const id = `claude-session-${nextSession}`;
  const session = getOrCreateSession(id, params.workDir || "");
  if (params.model) {
    session.model = params.model;
  }
  if (params.options && typeof params.options === "object") {
    for (const [key, value] of Object.entries(params.options)) {
      session.metadata[key] = String(value);
    }
  }
  return sessionSnapshot(session);
}

function resolveSession(id) {
  const session = sessions.get(id);
  if (!session) {
    const err = new Error("session not found");
    err.code = -32001;
    throw err;
  }
  return session;
}

function modelCatalog() {
  const raw = process.env.TABAGENT_CLAUDE_MODELS_JSON;
  if (raw) {
    try {
      const parsed = JSON.parse(raw);
      if (Array.isArray(parsed)) {
        return parsed;
      }
    } catch {
      // Fall back to the default catalog below.
    }
  }
  return [
    { id: "haiku", name: "Claude Haiku", provider: "anthropic", default: true, reasoning: false, contextWindow: 200000 },
    { id: "sonnet", name: "Claude Sonnet", provider: "anthropic", default: false, reasoning: true, contextWindow: 200000 },
    { id: "opus", name: "Claude Opus", provider: "anthropic", default: false, reasoning: true, contextWindow: 200000 },
  ];
}

function paginate(items, cursor, limit) {
  const start = Number.parseInt(cursor || "0", 10) || 0;
  const size = Number.parseInt(limit || "20", 10) || 20;
  const safeStart = Math.max(0, Math.min(start, items.length));
  const end = Math.min(items.length, safeStart + size);
  return {
    page: items.slice(safeStart, end),
    nextCursor: end < items.length ? String(end) : "",
  };
}

function listSessions(params) {
  const summaries = [];
  for (const id of sessionOrder) {
    const session = sessions.get(id);
    if (!session) {
      continue;
    }
    if (params.includeArchived !== true && session.metadata.archived === "true") {
      continue;
    }
    if (params.workDir && session.workDir !== params.workDir) {
      continue;
    }
    summaries.push({
      id: session.id,
      title: session.metadata.title || "",
      workDir: session.workDir,
      model: session.model,
      updatedAt: session.metadata.updatedAt || "",
      archived: session.metadata.archived === "true",
      metadata: session.metadata,
    });
  }
  const { page, nextCursor } = paginate(summaries, params.cursor, params.limit);
  return { sessions: page, nextCursor };
}

function readHistory(params) {
  const session = resolveSession(params.sessionId);
  const { page, nextCursor } = paginate(session.turns, params.cursor, params.limit);
  return { turns: page, nextCursor };
}

function readSettings(params) {
  const scope = params.scope || "global";
  return {
    scope,
    values: {
      driver: "claude",
      model: globalSettings.model,
      effort: globalSettings.effort,
    },
  };
}

function updateSettings(params) {
  const scope = params.scope || "global";
  const values = params.values || {};
  if (typeof values.model === "string" && values.model) {
    globalSettings.model = values.model;
  }
  if (typeof values.effort === "string" && values.effort) {
    globalSettings.effort = values.effort;
  }
  for (const session of sessions.values()) {
    if (values.model) {
      session.model = values.model;
    }
    if (values.effort) {
      session.effort = values.effort;
    }
  }
  return readSettings({ scope });
}

function approvalCommand(input) {
  if (!input || typeof input !== "object") {
    return "";
  }
  return String(input.command || input.cmd || input.path || "");
}

function questionItems(input) {
  const raw = input && Array.isArray(input.questions) ? input.questions : [];
  return raw.map((item, index) => ({
    id: item.id || `q-${index + 1}`,
    header: item.header || "",
    question: item.question || item.text || "",
    options: Array.isArray(item.options)
      ? item.options.map((option) => ({
          label: String(option.label || option.value || ""),
          value: String(option.value || option.label || ""),
          description: String(option.description || ""),
        }))
      : [],
    multiple: Boolean(item.multiple),
    allowCustom: Boolean(item.allowCustom),
  }));
}

function createApproval(session, turnId, toolName, input) {
  nextRequest += 1;
  const requestId = `approval-${nextRequest}`;
  const promise = new Promise((resolve) => {
    pendingApprovals.set(requestId, resolve);
  });
  emitEvent("approval_required", {
    sessionId: session.id,
    turnId,
    requestId,
    toolCallId: String(input && input.toolCallId ? input.toolCallId : requestId),
    tool: toolName,
    command: approvalCommand(input),
    reason: "",
    options: ["allow", "deny", "always"],
  });
  return { requestId, promise };
}

function createQuestion(session, turnId, toolName, input) {
  nextRequest += 1;
  const requestId = `question-${nextRequest}`;
  const promise = new Promise((resolve) => {
    pendingQuestions.set(requestId, resolve);
  });
  emitEvent("question_required", {
    sessionId: session.id,
    turnId,
    requestId,
    tool: toolName,
    questions: questionItems(input),
  });
  return { requestId, promise };
}

async function canUseTool(session, turnId, toolName, input) {
  if (toolName === "AskUserQuestion" || toolName === "ask_user_question") {
    const { promise } = createQuestion(session, turnId, toolName, input);
    const answers = await promise;
    return {
      behavior: "allow",
      updatedInput: { ...(input || {}), answers },
    };
  }
  const { promise } = createApproval(session, turnId, toolName, input);
  const decision = await promise;
  if (decision === "deny") {
    return { behavior: "deny", message: "denied by user" };
  }
  return { behavior: "allow", updatedInput: input || {} };
}

function activeTurn(session, turnId) {
  return session.activeTurns.get(turnId);
}

function finishTurn(session, turnId, status, text, error) {
  session.activeTurns.delete(turnId);
  emitEvent("turn_completed", {
    sessionId: session.id,
    turnId,
    status,
    text: text || "",
    error: error || "",
  });
}

function recordTurn(session, turnId, prompt, status, text) {
  const now = new Date().toISOString();
  session.turns.push({
    id: turnId,
    sessionId: session.id,
    prompt,
    status,
    startedAt: now,
    completedAt: now,
    items: [
      {
        id: `item-${session.turns.length + 1}`,
        kind: "message",
        role: "assistant",
        text,
        status,
        timestamp: now,
      },
    ],
  });
  session.metadata.updatedAt = now;
}

function handleAssistantMessage(session, turnId, message, state) {
  const blocks = message && message.message && Array.isArray(message.message.content)
    ? message.message.content
    : [];
  for (const block of blocks) {
    if (block.type === "text") {
      state.text += block.text || "";
      emitEvent("text_delta", { sessionId: session.id, turnId, text: block.text || "" });
    } else if (block.type === "thinking") {
      emitEvent("reasoning_delta", { sessionId: session.id, turnId, reasoning: block.thinking || "" });
    } else if (block.type === "tool_use") {
      emitEvent("tool_started", {
        sessionId: session.id,
        turnId,
        toolCallId: block.id || "",
        tool: block.name || "tool",
        status: "started",
      });
    }
  }
}

function handleUserMessage(session, turnId, message) {
  const blocks = message && message.message && Array.isArray(message.message.content)
    ? message.message.content
    : [];
  for (const block of blocks) {
    if (block.type === "tool_result") {
      emitEvent("tool_completed", {
        sessionId: session.id,
        turnId,
        toolCallId: block.tool_use_id || "",
        tool: "tool",
        status: block.is_error ? "failed" : "completed",
        output: typeof block.content === "string" ? block.content : "",
        isError: Boolean(block.is_error),
      });
    }
  }
}

async function handleSdkMessage(session, turnId, message, state) {
  if (!message || typeof message !== "object") {
    return;
  }
  if (message.type === "system" && message.session_id) {
    session.resumeId = message.session_id;
  }
  if (message.type === "assistant") {
    handleAssistantMessage(session, turnId, message, state);
  }
  if (message.type === "user") {
    handleUserMessage(session, turnId, message);
  }
  if (message.type === "result") {
    state.resultSeen = true;
    state.resultError = message.is_error ? String(message.result || "turn failed") : "";
    if (typeof message.result === "string" && state.text === "") {
      state.text = message.result;
      emitEvent("text_delta", { sessionId: session.id, turnId, text: message.result });
    }
  }
}

async function runTurn(session, params) {
  const turnId = params.turnId || `turn-${session.turns.length + 1}`;
  const abortController = new AbortController();
  session.activeTurns.set(turnId, { abortController });
  const sdk = await loadSdk();
  const queryFn = sdk.query || (sdk.default && sdk.default.query);
  if (typeof queryFn !== "function") {
    finishTurn(session, turnId, "failed", "", "SDK query function unavailable");
    recordTurn(session, turnId, params.prompt || "", "failed", "");
    return;
  }
  const options = {
    abortController,
    cwd: session.workDir,
    canUseTool: (toolName, input) => canUseTool(session, turnId, toolName, input),
  };
  if (session.resumeId) {
    options.resume = session.resumeId;
  }
  if (params.model || session.model) {
    options.model = params.model || session.model;
  }
  if (params.effort || session.effort) {
    options.effort = params.effort || session.effort;
  }
  if (cliBinary) {
    options.pathToClaudeCodeExecutable = cliBinary;
  }
  const state = { text: "", resultSeen: false, resultError: "" };
  try {
    const stream = queryFn({ prompt: params.prompt || "", options });
    for await (const message of stream) {
      await handleSdkMessage(session, turnId, message, state);
    }
    if (state.resultError) {
      finishTurn(session, turnId, "failed", state.text, state.resultError);
      recordTurn(session, turnId, params.prompt || "", "failed", state.text);
      return;
    }
    finishTurn(session, turnId, "completed", state.text, "");
    recordTurn(session, turnId, params.prompt || "", "completed", state.text);
  } catch (error) {
    if (abortController.signal.aborted || (error && error.name === "AbortError")) {
      finishTurn(session, turnId, "cancelled", state.text, "");
      recordTurn(session, turnId, params.prompt || "", "cancelled", state.text);
      return;
    }
    const message = error && error.message ? error.message : String(error);
    finishTurn(session, turnId, "failed", state.text, message);
    recordTurn(session, turnId, params.prompt || "", "failed", state.text);
  }
}

async function handleRequest(request) {
  const method = request.method;
  const params = request.params || {};
  try {
    switch (method) {
      case "initialize": {
        await loadSdk();
        sendResult(request.id, { protocolVersion: 1 });
        return;
      }
      case "create_session":
        sendResult(request.id, createSession(params));
        return;
      case "resume_session": {
        const existing = sessions.get(params.sessionId);
        if (!existing) {
          const err = new Error("session not found");
          err.code = -32001;
          throw err;
        }
        if (params.workDir) {
          existing.workDir = params.workDir;
        }
        sendResult(request.id, sessionSnapshot(existing));
        return;
      }
      case "send": {
        const session = resolveSession(params.sessionId);
        const turnId = params.turnId || `turn-${session.turns.length + 1}`;
        sendResult(request.id, { turnId });
        runTurn(session, { ...params, turnId }).catch(() => {});
        return;
      }
      case "cancel": {
        const session = resolveSession(params.sessionId);
        const entry = activeTurn(session, params.turnId);
        if (entry) {
          entry.abortController.abort();
        }
        sendResult(request.id, {});
        return;
      }
      case "permission_decision": {
        const resolve = pendingApprovals.get(params.requestId);
        if (resolve) {
          pendingApprovals.delete(params.requestId);
          resolve(String(params.decision || "deny"));
        }
        sendResult(request.id, {});
        return;
      }
      case "question_answer": {
        const resolve = pendingQuestions.get(params.requestId);
        if (resolve) {
          pendingQuestions.delete(params.requestId);
          resolve(params.answers || {});
        }
        sendResult(request.id, {});
        return;
      }
      case "list_sessions":
        sendResult(request.id, listSessions(params));
        return;
      case "read_history":
        sendResult(request.id, readHistory(params));
        return;
      case "list_models":
        sendResult(request.id, { models: modelCatalog() });
        return;
      case "read_settings":
        sendResult(request.id, readSettings(params));
        return;
      case "update_settings":
        sendResult(request.id, updateSettings(params));
        return;
      case "close":
        for (const session of sessions.values()) {
          for (const entry of session.activeTurns.values()) {
            entry.abortController.abort();
          }
        }
        sendResult(request.id, {});
        process.exit(0);
        return;
      default:
        sendError(request.id, -32601, "method not found");
    }
  } catch (error) {
    const message = error && error.message ? error.message : String(error);
    const code = error && Number.isInteger(error.code) ? error.code : -32000;
    sendError(request.id, code, message);
  }
}

const rl = createInterface({ input: process.stdin, crlfDelay: Infinity });
rl.on("line", (line) => {
  const trimmed = line.trim();
  if (!trimmed) {
    return;
  }
  let request;
  try {
    request = JSON.parse(trimmed);
  } catch {
    sendError(null, -32700, "parse error");
    return;
  }
  handleRequest(request).catch((error) => {
    sendError(request.id, -32603, error && error.message ? error.message : String(error));
  });
});
rl.on("close", () => {
  process.exit(0);
});
