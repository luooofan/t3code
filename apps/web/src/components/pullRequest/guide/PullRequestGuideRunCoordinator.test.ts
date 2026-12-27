import { mSource } from "gt-react";
import {
  createRouter,
  createRootRoute,
  createMemoryHistory,
  type AnyRouter,
} from "@tanstack/react-router";
import { EnvironmentId, ProjectId } from "@t3tools/contracts/baseSchemas";
import type { PullRequestRef } from "@t3tools/contracts/pullRequest";
import type { PullRequestReviewGuideResult } from "@t3tools/contracts/pullRequestReviewGuide";
import * as Effect from "effect/Effect";
import * as AsyncResult from "effect/reactivity/AsyncResult";
import * as Atom from "effect/reactivity/Atom";
import * as AtomRegistry from "effect/reactivity/AtomRegistry";
import { expect, it, vi } from "vite-plus/test";

import { __setClientSettingsForTests, getClientSettings } from "~/hooks/useSettings";
import { guideRunKey, useGuideRunStore } from "./guideRunStore";
import { startGuideRunNotifications } from "./PullRequestGuideRunCoordinator";

const guides = vi.hoisted(() => ({
  family: null as unknown as (key: string) => unknown,
}));
vi.mock(import("~/state/pullRequests"), async (original) => {
  const actual = await original();
  return {
    ...actual,
    pullRequestEnvironment: {
      ...actual.pullRequestEnvironment,
      reviewGuide: ((target: { environmentId: string; input: PullRequestRef }) =>
        guides.family(`${target.environmentId}:${target.input.number}`)) as never,
    },
  };
});

const guideAtom = Atom.family((_key: string) =>
  Atom.make<AsyncResult.AsyncResult<PullRequestReviewGuideResult, never>>(AsyncResult.initial()),
);
guides.family = guideAtom;

const environmentId = EnvironmentId.make("env-1");
function reference(number: number): PullRequestRef {
  return { projectId: ProjectId.make("project-1"), repository: "acme/app", number };
}
const running = {
  guide: null,
  run: { _tag: "Running" },
} as unknown as PullRequestReviewGuideResult;
const idle = { guide: null, run: null } as unknown as PullRequestReviewGuideResult;

function setup(router = { navigate: vi.fn() } as unknown as AnyRouter) {
  useGuideRunStore.setState({ watches: {} });
  const registry = AtomRegistry.make();
  const refresh = vi.spyOn(registry, "refresh");
  const refreshed = () =>
    refresh.mock.calls.flatMap(([atom]) =>
      [1, 2].filter((number) => atom === guideAtom(`${environmentId}:${number}`)).map(String),
    );
  const stop = startGuideRunNotifications(registry, router, mSource);
  const watch = (number: number, since = 0) =>
    useGuideRunStore.getState().watch({
      environmentId,
      reference: reference(number),
      title: null,
      previousGuideAt: null,
      previousFailedAt: null,
      since,
    });
  return { registry, refreshed, stop, watch };
}

it("polls each watched run once, however often the watches change", () => {
  using _timers = { [Symbol.dispose]: () => vi.useRealTimers() };
  vi.useFakeTimers();
  const { registry, refreshed, stop, watch } = setup();
  registry.set(guideAtom(`${environmentId}:1`), AsyncResult.success(running));
  registry.set(guideAtom(`${environmentId}:2`), AsyncResult.success(running));
  watch(1);
  watch(2);
  vi.advanceTimersByTime(5_000);
  expect(refreshed().toSorted()).toEqual(["1", "2"]);
  stop();
});

it("does not report the previous run's failure when a Running answer starts a watch", () => {
  using _timers = { [Symbol.dispose]: () => vi.useRealTimers() };
  vi.useFakeTimers();
  const { registry, stop } = setup();
  const atom = guideAtom(`${environmentId}:1`);
  const key = guideRunKey(environmentId, reference(1));
  registry.set(
    atom,
    AsyncResult.success({
      guide: null,
      run: { _tag: "Failed", failedAt: "2026-10-01T00:00:00.000Z", detail: "old failure" },
    } as unknown as PullRequestReviewGuideResult),
  );
  // What the reviewGuide answer handler does before the Running answer replaces the atom's value.
  useGuideRunStore.getState().watch({
    environmentId,
    reference: reference(1),
    title: null,
    previousGuideAt: null,
    previousFailedAt: null,
    since: 0,
    answeredRunning: true,
  });
  expect(useGuideRunStore.getState().watches[key]).toBeDefined();
  registry.set(atom, AsyncResult.success(running));
  expect(useGuideRunStore.getState().watches[key]).toBeDefined();
  registry.set(atom, AsyncResult.success(idle));
  expect(useGuideRunStore.getState().watches[key]).toBe(undefined);
  stop();
});

it("lets a status read slower than the poll interval finish", async () => {
  using _timers = { [Symbol.dispose]: () => vi.useRealTimers() };
  vi.useFakeTimers();
  let reads = 0;
  let interrupted = 0;
  const replies: Array<(result: PullRequestReviewGuideResult) => void> = [];
  const slowAtom = Atom.make(
    Effect.gen(function* () {
      reads += 1;
      if (reads === 1) return running;
      return yield* Effect.promise(
        (signal) =>
          new Promise<PullRequestReviewGuideResult>((resolve) => {
            replies.push(resolve);
            signal.addEventListener("abort", () => {
              interrupted += 1;
            });
          }),
      );
    }),
  );
  const family = guides.family;
  guides.family = () => slowAtom;
  using _family = { [Symbol.dispose]: () => (guides.family = family) };
  vi.stubGlobal("document", { visibilityState: "hidden", hasFocus: () => false });
  using _document = { [Symbol.dispose]: () => vi.unstubAllGlobals() };
  const { stop, watch } = setup();
  const key = guideRunKey(environmentId, reference(1));
  watch(1);
  // The first poll starts a read that is still pending when the second poll fires.
  await vi.advanceTimersByTimeAsync(10_000);
  expect(interrupted).toBe(0);
  replies[0]?.({
    guide: null,
    run: { _tag: "Failed", failedAt: "2026-12-01T00:00:00.000Z", detail: "boom" },
  } as unknown as PullRequestReviewGuideResult);
  await vi.advanceTimersByTimeAsync(0);
  expect(useGuideRunStore.getState().watches[key]).toBe(undefined);
  stop();
});

it.each(["Review guide ready", "Review guide failed"])(
  "links %s to the right environment, project, host and guide tab",
  async (expectedTitle) => {
    const router = createRouter({ routeTree: createRootRoute(), history: createMemoryHistory() });
    const { registry, stop } = setup(router);
    const showNotification = vi.fn(async (_title: string, _options: NotificationOptions) => {});
    const registration = { active: { state: "activated" }, showNotification };
    const prior = getClientSettings();
    using _cleanup = {
      [Symbol.dispose]() {
        stop();
        registration.active.state = "redundant";
        registry.dispose();
        __setClientSettingsForTests(prior);
        vi.unstubAllGlobals();
      },
    };
    vi.stubGlobal("window", {});
    vi.stubGlobal("Notification", { permission: "granted" });
    vi.stubGlobal("navigator", {
      userAgent: "iPad",
      serviceWorker: { register: async () => registration },
    });
    vi.stubGlobal("document", { visibilityState: "hidden" });
    __setClientSettingsForTests({ ...prior, notificationMode: "notifications" });
    const ref = { ...reference(1), host: "git.example" };
    const key = guideRunKey(environmentId, ref);
    const atom = guideAtom(`${environmentId}:1`);
    registry.set(atom, AsyncResult.success(running));
    useGuideRunStore.getState().watch({
      environmentId,
      reference: ref,
      title: "Review",
      since: 0,
      previousGuideAt: null,
      previousFailedAt: null,
    });
    registry.set(
      atom,
      AsyncResult.success(
        (expectedTitle === "Review guide ready"
          ? { guide: { generatedAt: "2026-12-01T00:00:00.000Z" }, run: null }
          : {
              guide: null,
              run: { _tag: "Failed", failedAt: "2026-12-01T00:00:00.000Z", detail: "error" },
            }) as unknown as PullRequestReviewGuideResult,
      ),
    );
    await vi.waitFor(() => expect(showNotification).toHaveBeenCalledOnce());
    const [title, options] = showNotification.mock.calls[0]!;
    expect(title).toBe(expectedTitle);
    expect(options.silent).toBe(true);
    const url = new URL(options.data.href, "https://app.test");
    expect(url.pathname).toBe("/pull-requests");
    expect(Object.fromEntries(url.searchParams)).toMatchObject({
      selectedEnvironmentId: environmentId,
      selectedProjectId: ref.projectId,
      selectedHost: ref.host,
      repository: ref.repository,
      number: "1",
    });
    expect(new URLSearchParams(url.hash.slice(1)).get("t3-guide")).toBe(key);
  },
);
