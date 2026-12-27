// The standalone sender consumes full T3 v2 rows. Keep wire fields and notification
// policy here so a desktop upgrade can be reviewed independently of Web Push delivery.
export const protocolVersion = 2;
export const streams = [
  "subscribeAuthAccess",
  "subscribeServerConfig",
  "orchestration.subscribeShell",
];
const [accessStream, settingsStream, shellStream] = streams;

function observation(row) {
  const pending = row.pendingRuntimeRequest;
  const child = row.lineage?.relationshipToParent === "subagent" || row.lineage?.workflowStep;
  let kind;
  let id = row.latestRunId;
  if (pending) {
    kind = pending.kind === "user_input" ? "input" : "approval";
    id = pending.id;
  } else if (!child && !row.delegatedFrom && !row.latestRunStopRequested && !row.latestRunQuiet) {
    if (row.status === "failed") kind = "failed";
    if (
      row.status === "completed" &&
      !row.activeRunId &&
      !row.activityRunStatus &&
      !row.runningSubagentCount &&
      !(row.pendingBackgroundTasks ?? []).some(
        (t) => !t.taskId?.startsWith("pull-request-watch:"),
      ) &&
      !(Date.parse(row.snoozedUntil) > Date.now())
    )
      kind = "completed";
  }
  // Keep only delivery metadata. Never retain prompts, diffs, errors or thread titles.
  return {
    id: row.id,
    projectId: row.projectId,
    tags: row.tags ?? [],
    kind,
    backgroundWake: row.latestRunBackgroundWake,
    parent:
      row.delegatedFrom?.threadId ??
      (child || row.lineage?.sideChat ? row.lineage.parentThreadId : null),
    key: kind && id ? JSON.stringify([row.id, pending ? "request" : kind, id]) : null,
  };
}

export function createT3Events({ onTransition, onAccessChange }) {
  const sessions = new Map();
  const rows = new Map();
  let hideTags = false;
  let hidden = [];
  let access = false;
  let settings = false;
  let snapshot = false;
  const ready = () => access && settings && snapshot;
  const valid = (sessionId) => access && sessions.get(sessionId) > Date.now();

  function permitted(row, device) {
    if (device.onlyNeeded && row.kind === "completed") return false;
    if (device.projects && !device.projects.includes(row.projectId)) return false;
    if (!hideTags || !hidden.length) return true;
    const seen = new Set();
    let thread = row;
    while (thread?.parent && !seen.has(thread.id)) {
      seen.add(thread.id);
      thread = rows.get(thread.parent);
    }
    return !!thread && !seen.has(thread.id) && !hidden.some((tag) => thread.tags.includes(tag));
  }
  function reset() {
    sessions.clear();
    rows.clear();
    snapshot = settings = access = false;
  }

  function update(thread, initial) {
    const row = observation(thread);
    const previous = rows.get(row.id);
    rows.set(row.id, row);
    if (initial || previous?.key === row.key) return;
    onTransition(row, previous);
  }

  function ingest(stream, item) {
    if (stream === accessStream) {
      const add = (session) => {
        const scopes = session.permissions ?? session.scopes;
        if (session.method === "browser-session-cookie" && scopes.includes("orchestration:read")) {
          sessions.set(session.sessionId, Date.parse(session.expiresAt));
        } else sessions.delete(session.sessionId);
      };
      if (item.type === "snapshot") {
        sessions.clear();
        for (const session of item.payload.clientSessions) add(session);
        access = true;
      }
      if (item.type === "clientUpserted") add(item.payload);
      if (item.type === "clientRemoved") sessions.delete(item.payload.sessionId);
      if (access) onAccessChange(valid);
    } else if (stream === settingsStream) {
      const patch = item.type === "settingsPatched";
      const value =
        item.type === "snapshot"
          ? item.config.settings
          : item.type === "settingsUpdated"
            ? item.payload.settings
            : patch
              ? item.payload.set
              : null;
      if (!value) return;
      const cleared = item.payload?.reset ?? [];
      if (!patch || cleared.includes("hideTaggedThreads")) hideTags = false;
      if (!patch || cleared.includes("hiddenThreadTags")) hidden = [];
      hideTags = value.hideTaggedThreads ?? hideTags;
      if (value.hiddenThreadTags)
        hidden = value.hiddenThreadTags.map((tag) => tag.trim()).filter(Boolean);
      settings = true;
    } else if (stream === shellStream) {
      if (item.kind === "snapshot") {
        // Project enrichment snapshots intentionally have no thread rows.
        if (item.resolvedRepositoryIdentityRoots !== undefined) return;
        rows.clear();
        for (const thread of item.snapshot.threads) update(thread, true);
        snapshot = true;
      } else if (item.kind === "thread.updated") {
        if (item.location === "active" && !item.thread.deletedAt && !item.thread.archivedAt)
          update(item.thread, false);
        else rows.delete(item.thread.id);
      } else if (item.kind === "thread.removed") rows.delete(item.threadId);
      else if (item.kind === "thread.patched" || item.kind === "snapshot-required")
        throw new Error("Resync required");
    }
  }

  return {
    ingest,
    ready,
    valid,
    reset,
    permitted,
    isCurrent(row, device) {
      const current = rows.get(row.id);
      return !!current && current.key === row.key && permitted(current, device);
    },
  };
}
