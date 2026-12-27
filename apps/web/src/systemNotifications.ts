import { msg } from "gt-react";

import { browserClientOs } from "./connection/clientMetadata";
import { usesNotificationWorker } from "./threadNotifications";
import { randomUUID } from "./lib/utils";
import type { MessageResolver } from "./i18n/messages";

const WORKER = "/notification-sw.js";
// A dedicated scope leaves the app, authentication and API requests uncontrolled.
const SCOPE = "/__t3-notifications__/";
const registrationError = msg(
  "Could not start the notification service. Reload T3 Code over HTTPS and try again. Sound only is still available.",
);
const displayError = msg(
  "The system could not show the notification. Check notification settings and try again.",
);
const permissionError = msg(
  "Allow notifications in your browser or system settings, then choose this option again. Sound only is still available.",
);
const unsupported = msg(
  "Notifications need a supported browser over HTTPS, or the desktop app. Sound only is still available.",
);

function serviceWorkers() {
  try {
    return navigator.serviceWorker;
  } catch {
    // Storage restrictions can block even reading this property.
    return undefined;
  }
}

async function activateWorker(container: ServiceWorkerContainer) {
  // Registering the same script and scope reuses the registration. "ready" waits
  // for a worker covering this page, which this one deliberately never does.
  const registration = await container.register(WORKER, { scope: SCOPE });
  const worker = registration.active ?? registration.installing ?? registration.waiting;
  if (!worker || typeof registration.showNotification !== "function") throw new Error();
  if (worker.state !== "activated") {
    await new Promise<void>((resolve, reject) => {
      const changed = () => {
        if (worker.state !== "activated" && worker.state !== "redundant") return;
        worker.removeEventListener("statechange", changed);
        if (worker.state === "activated") resolve();
        else reject();
      };
      worker.addEventListener("statechange", changed);
      changed();
    });
  }
  return registration;
}

let active: ServiceWorkerRegistration | undefined;
let registering: Promise<ServiceWorkerRegistration> | undefined;

export async function notificationRegistration() {
  if (active?.active?.state === "activated") return active;
  const container = serviceWorkers();
  if (!container) throw new Error();
  registering ??= withTimeout(activateWorker(container)).finally(() => {
    registering = undefined;
  });
  active = await registering;
  return active;
}

async function withTimeout<T>(operation: Promise<T>) {
  let timer: ReturnType<typeof setTimeout> | undefined;
  try {
    return await Promise.race([
      operation,
      new Promise<never>((_, reject) => {
        timer = setTimeout(reject, 10_000);
      }),
    ]);
  } finally {
    clearTimeout(timer);
  }
}

/** Call directly from the mode selection or test button, before yielding the gesture. */
export async function enableSystemNotifications(m: MessageResolver): Promise<string | null> {
  if (
    !window.desktopBridge &&
    browserClientOs(navigator) === "iOS" &&
    !("standalone" in navigator && navigator.standalone) &&
    !window.matchMedia("(display-mode: standalone)").matches
  ) {
    return m(
      msg(
        "Add T3 Code to your Home Screen in Safari, then open it there to enable notifications. Sound only is still available.",
      ),
    );
  }
  if (!window.isSecureContext || typeof Notification === "undefined") return m(unsupported);
  const worker = usesNotificationWorker();
  if (worker && !serviceWorkers()?.register) return m(unsupported);
  if (Notification.permission !== "granted") {
    if (Notification.permission === "denied") return m(permissionError);
    if (typeof Notification.requestPermission !== "function") return m(unsupported);
    try {
      if ((await Notification.requestPermission()) !== "granted") return m(permissionError);
    } catch {
      return m(
        msg(
          "Could not request notification permission. Reopen T3 Code and try again. Sound only is still available.",
        ),
      );
    }
  }
  if (worker) {
    try {
      await notificationRegistration();
    } catch {
      return m(registrationError);
    }
  }
  return null;
}

export interface SystemNotification {
  readonly id?: string;
  readonly close: () => void;
  readonly shown: Promise<string | null>;
}

interface Presentation {
  title: string;
  body: string;
  tag: string;
  sound: boolean;
  requireInteraction?: boolean;
  href: () => string;
  onClick: () => void;
  onClose?: () => void;
}

export function showSystemNotification(
  input: Presentation,
  m: MessageResolver,
): SystemNotification {
  const { title, body, tag } = input;
  if (!usesNotificationWorker()) {
    try {
      const notification = new Notification(title, {
        body,
        tag,
        silent: true,
        requireInteraction: input.requireInteraction ?? false,
      });
      notification.addEventListener("click", input.onClick);
      if (input.onClose) notification.addEventListener("close", input.onClose);
      const shown = new Promise<void>((resolve, reject) => {
        notification.addEventListener("show", () => resolve(), { once: true });
        notification.addEventListener("error", () => reject(), { once: true });
      });
      return {
        close: () => notification.close(),
        shown: (window.desktopBridge ? shown : withTimeout(shown)).then(
          () => null,
          () => m(displayError),
        ),
      };
    } catch {
      return { close: () => {}, shown: Promise.resolve(m(displayError)) };
    }
  }

  const id = randomUUID();
  let closed = false;
  let displayed: ServiceWorkerRegistration | undefined;
  const withdraw = async (registration: ServiceWorkerRegistration) => {
    const notifications = await registration.getNotifications({ tag });
    for (const notification of notifications) {
      if (notification.data?.id === id) notification.close();
    }
  };
  const show = async () => {
    const registration = await notificationRegistration().catch(() => null);
    if (closed) return null;
    if (!registration) return m(registrationError);
    try {
      await registration.showNotification(title, {
        body,
        tag,
        silent: !input.sound,
        data: { id, href: input.href() },
      });
      displayed = registration;
      if (closed) void withdraw(registration).catch(() => undefined);
      return null;
    } catch {
      active = undefined;
      return m(displayError);
    }
  };
  return {
    id,
    shown: withTimeout(show()).catch(() => m(displayError)),
    close: () => {
      closed = true;
      if (displayed) void withdraw(displayed).catch(() => undefined);
    },
  };
}

export function listenForSystemNotifications(
  open: (url: URL) => void,
  forget: (tag: string, id: string) => void,
) {
  const container = !window.desktopBridge && serviceWorkers();
  if (!container) return () => {};
  const onMessage = (event: MessageEvent) => {
    const { data, source } = event;
    if (
      event.origin !== location.origin ||
      !source ||
      !("scriptURL" in source) ||
      source.scriptURL !== new URL(WORKER, location.origin).href ||
      typeof data?.id !== "string" ||
      typeof data.tag !== "string"
    )
      return;
    if (data.type === "t3-open" && typeof data.href === "string") {
      let url: URL;
      try {
        url = new URL(data.href, location.origin);
      } catch {
        return;
      }
      if (
        url.origin !== location.origin ||
        url.protocol !== location.protocol ||
        url.pathname.startsWith("//")
      )
        return;
      open(url);
      event.ports[0]?.postMessage(true);
    } else if (data.type !== "t3-close") return;
    forget(data.tag, data.id);
  };
  container.addEventListener("message", onMessage);
  return () => container.removeEventListener("message", onMessage);
}
