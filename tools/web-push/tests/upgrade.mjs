// Run in the full checkout after applying an upstream snapshot. The installed Mac
// sender and its standalone tests never import the monorepo or need TypeScript.
import * as NodeAssert from "node:assert/strict";
import * as NodeTest from "node:test";
import { ORCHESTRATION_PROTOCOL_VERSION } from "../../../packages/contracts/src/environment.ts";
import { WS_METHODS } from "../../../packages/contracts/src/rpc.ts";
import { AuthClientSession } from "../../../packages/contracts/src/auth.ts";
import { ServerSettings } from "../../../packages/contracts/src/settings.ts";
import {
  ORCHESTRATION_V2_WS_METHODS,
  OrchestrationV2PendingRuntimeRequestSummary,
  OrchestrationV2RunStatus,
  OrchestrationV2ShellStreamItemBase,
  OrchestrationV2ThreadShell,
} from "../../../packages/contracts/src/orchestrationV2.ts";
import { resolveThreadAlertKinds } from "../../../packages/client-runtime/src/state/threadAlertKinds.ts";
import { hiddenThreadKeys } from "../../../packages/client-runtime/src/state/threadTagFilter.ts";
import { threadKey } from "../../../packages/client-runtime/src/state/entities.ts";
import { createT3Events, protocolVersion, streams } from "../t3-events.mjs";

NodeTest.test("T3 still exposes the sender's RPC streams and subscription fields", () => {
  NodeAssert.equal(protocolVersion, ORCHESTRATION_PROTOCOL_VERSION);
  NodeAssert.deepEqual(streams, [
    WS_METHODS.subscribeAuthAccess,
    WS_METHODS.subscribeServerConfig,
    ORCHESTRATION_V2_WS_METHODS.subscribeShell,
  ]);
  const kinds = OrchestrationV2ShellStreamItemBase.members.map((item) => item.fields.kind.literal);
  for (const kind of [
    "snapshot",
    "thread.updated",
    "thread.removed",
    "thread.patched",
    "snapshot-required",
  ]) {
    NodeAssert.ok(kinds.includes(kind), "Missing shell event: " + kind);
  }
  for (const key of ["sessionId", "method", "expiresAt"])
    NodeAssert.ok(AuthClientSession.fields[key], key);
  NodeAssert.ok(AuthClientSession.fields.permissions ?? AuthClientSession.fields.scopes);
  for (const key of ["hideTaggedThreads", "hiddenThreadTags"])
    NodeAssert.ok(ServerSettings.fields[key], key);
  for (const key of [
    "id",
    "projectId",
    "tags",
    "lineage",
    "delegatedFrom",
    "pendingRuntimeRequest",
    "pendingBackgroundTasks",
    "runningSubagentCount",
    "activeRunId",
    "activityRunStatus",
    "status",
    "snoozedUntil",
    "archivedAt",
    "deletedAt",
  ]) {
    NodeAssert.ok(OrchestrationV2ThreadShell.fields[key], "Missing shell field: " + key);
  }
});

// Additions can change the meaning of a completion without a protocol version bump.
NodeTest.test(
  "review new run outcomes and requests against ThreadNotificationCoordinator before upgrading",
  () => {
    NodeAssert.deepEqual(
      Object.keys(OrchestrationV2ThreadShell.fields)
        .filter((key) => key.startsWith("latestRun"))
        .sort(),
      [
        "latestRunBackgroundWake",
        "latestRunCompletedAt",
        "latestRunId",
        "latestRunQuiet",
        "latestRunRequestedAt",
        "latestRunStartedAt",
        "latestRunStopRequested",
      ],
    );
    NodeAssert.deepEqual([...OrchestrationV2RunStatus.literals].sort(), [
      "cancelled",
      "completed",
      "failed",
      "interrupted",
      "preparing",
      "queued",
      "rolled_back",
      "running",
      "starting",
      "waiting",
    ]);
    const requests = OrchestrationV2PendingRuntimeRequestSummary.fields.kind.members.flatMap(
      (kind) => kind.literals,
    );
    NodeAssert.deepEqual(requests.sort(), [
      "auth_refresh",
      "command",
      "dynamic_tool_call",
      "file-change",
      "file-read",
      "mcp-elicitation",
      "permission",
      "user_input",
    ]);
  },
);

NodeTest.test("sender follows T3's only-when-needed and inherited hidden tag policies", () => {
  const [, settings, shell] = streams;
  const parent = { id: "p", lineage: { parentThreadId: null }, tags: ["private"] };
  const child = {
    id: "c",
    lineage: { parentThreadId: "p", relationshipToParent: "subagent" },
    pendingRuntimeRequest: { id: "request", kind: "command" },
  };
  const rows = [];
  const events = createT3Events({ onTransition: (row) => rows.push(row) });
  events.ingest(shell, { kind: "snapshot", snapshot: { threads: [parent] } });
  const send = (thread) =>
    events.ingest(shell, { kind: "thread.updated", location: "active", thread });
  send({ id: "t", status: "completed", latestRunId: "r" });
  send({ id: "t", status: "failed", latestRunId: "s" });
  send({ id: "t", pendingRuntimeRequest: { id: "input", kind: "user_input" } });
  send(child);
  NodeAssert.deepEqual(
    rows.map((row) => row.kind),
    ["completed", "failed", "input", "approval"],
  );
  for (const onlyNeeded of [false, true]) {
    const rules = resolveThreadAlertKinds(onlyNeeded);
    NodeAssert.deepEqual(
      rows.map((row) => events.permitted(row, { onlyNeeded })),
      [
        rules.notifyOnCompletion,
        rules.notifyOnFailure,
        rules.notifyOnInput,
        rules.notifyOnApproval,
      ],
    );
  }
  for (const hiddenTags of [["private"], ["other"]]) {
    const environmentId = "env";
    events.ingest(settings, {
      type: "settingsUpdated",
      payload: { settings: { hideTaggedThreads: true, hiddenThreadTags: hiddenTags } },
    });
    const hidden = hiddenThreadKeys([{ environmentId, threads: [parent, child], hiddenTags }]);
    NodeAssert.equal(
      events.permitted(rows.at(-1), {}),
      !hidden.has(threadKey({ environmentId, threadId: child.id })),
    );
  }
});
