// A suspended page cannot supply translations or validate a URL. Use only generic
// labels and build the destination here, even when the LAN is unreachable.
const labels = {
  de: [
    "Testbenachrichtigung",
    "Thread abgeschlossen",
    "Thread fehlgeschlagen",
    "Genehmigung erforderlich",
    "Eingabe nötig",
  ],
  en: ["Test notification", "Thread completed", "Thread failed", "Approval needed", "Input needed"],
  es: [
    "Probar notificación",
    "Hilo completado",
    "El hilo falló",
    "Se necesita aprobación",
    "Se necesita una respuesta",
  ],
  fr: [
    "Tester les notifications",
    "Fil terminé",
    "Échec du fil",
    "Approbation requise",
    "Réponse requise",
  ],
  ja: [
    "通知をテスト",
    "スレッドが完了しました",
    "スレッドが失敗しました",
    "承認が必要です",
    "入力が必要です",
  ],
  ko: ["알림 테스트", "스레드 완료됨", "스레드 실패", "승인 필요", "입력 필요"],
  pl: [
    "Testuj powiadomienie",
    "Wątek ukończony",
    "Wątek nie powiódł się",
    "Wymagane zatwierdzenie",
    "Wymagane dane",
  ],
  "pt-BR": [
    "Testar notificação",
    "Thread concluída",
    "A thread falhou",
    "Aprovação necessária",
    "Resposta necessária",
  ],
  ru: [
    "Проверить уведомление",
    "Тред завершён",
    "Ошибка в треде",
    "Нужно подтверждение",
    "Нужен ввод",
  ],
  sv: [
    "Testa notis",
    "Tråden slutfördes",
    "Tråden misslyckades",
    "Godkännande behövs",
    "Input behövs",
  ],
  zh: ["测试通知", "会话已完成", "会话失败", "需要批准", "需要输入"],
};
const kinds = ["test", "completed", "failed", "approval", "input"];

// This registration only hosts notifications. It never claims pages or intercepts fetches.
self.addEventListener("install", (event) => event.waitUntil(self.skipWaiting()));
self.addEventListener("message", (event) => {
  if (event.data === "t3-push-version") event.ports[0]?.postMessage(2);
});

// Store a single receipt on this origin, independent of reachability of the Mac.
// No subscription, route, tag, title, or browser error text belongs in this record.
function saveReceipt(receipt) {
  return new Promise((resolve, reject) => {
    const open = self.indexedDB.open("t3-push-receipts", 1);
    open.onupgradeneeded = () => open.result.createObjectStore("latest");
    open.onerror = open.onblocked = reject;
    open.onsuccess = () => {
      const db = open.result;
      const tx = db.transaction("latest", "readwrite");
      tx.oncomplete = resolve;
      tx.onabort = reject;
      const store = tx.objectStore("latest");
      const prior = store.get("push");
      prior.onsuccess = () => {
        if (!prior.result || prior.result.at <= receipt.at) store.put(receipt, "push");
      };
      db.close();
    };
  });
}

function record(event, id, shown) {
  const receipt = { id, at: Date.now(), stage: "received" };
  const result = shown.then(
    () => "shown",
    (error) => (error?.name === "NotAllowedError" ? "denied" : "failed"),
  );
  const write = async () => {
    await saveReceipt(receipt);
    const stage = await result;
    await saveReceipt({ ...receipt, stage });
    const clients = await windows();
    for (const client of clients) client.postMessage({ type: "t3-push-receipt" }, []);
  };
  event.waitUntil(
    Promise.race([
      write().catch(() => undefined),
      new Promise((resolve) => setTimeout(resolve, 3000)),
    ]),
  );
}

self.addEventListener("push", (event) => {
  let data;
  try {
    data = event.data?.json();
  } catch {
    // Every visible-only push must display a notification, even on a version mismatch.
  }
  const kind = kinds.indexOf(data?.kind);
  const locale = typeof data?.locale === "string" ? data.locale : "en";
  const language = locale.split("-")[0];
  const messages = Object.hasOwn(labels, locale)
    ? labels[locale]
    : Object.hasOwn(labels, language)
      ? labels[language]
      : labels.en;
  const segment = (value) =>
    typeof value === "string" && value.length > 0 && ![".", ".."].includes(value);
  const href =
    kind > 0 && segment(data.environmentId) && segment(data.threadId)
      ? "/" + encodeURIComponent(data.environmentId) + "/" + encodeURIComponent(data.threadId)
      : kind === 0
        ? "/settings/general"
        : "/";
  const id =
    typeof data?.id === "string" && /^[a-f0-9-]{36}$/i.test(data.id)
      ? data.id
      : crypto.randomUUID();
  const display = async () => {
    await self.registration.showNotification(kind === 0 ? "T3 Code · Web Push" : "T3 Code", {
      body: messages[kind] ?? "T3 Code",
      tag: typeof data?.tag === "string" ? data.tag : "t3-push",
      silent: data?.silent !== false,
      data: { id, href },
    });
  };
  // Call WebKit immediately. Neither diagnostics nor a network request gates display.
  const shown = display();
  event.waitUntil(shown);
  try {
    if (self.indexedDB) record(event, id, shown);
  } catch {
    // Storage access may be denied. The notification is already in flight.
  }
});

async function windows() {
  const clients = await self.clients.matchAll({ type: "window", includeUncontrolled: true });
  return clients.filter(
    (client) =>
      client.frameType !== "nested" && new URL(client.url).origin === self.location.origin,
  );
}

function deliver(client, data) {
  // A window can be reloading or serving another same-origin app. Only a T3
  // router acknowledges the message. Never navigate a live editor away.
  return new Promise((resolve) => {
    const { port1, port2 } = new MessageChannel();
    const finish = (accepted) => {
      clearTimeout(timer);
      port1.close();
      resolve(accepted);
    };
    const timer = setTimeout(() => finish(false), 1000);
    port1.onmessage = (event) => finish(event.data === true);
    client.postMessage(data, [port2]);
  });
}

async function openNotification(notification) {
  const { href, id } = notification.data ?? {};
  if (typeof href !== "string" || typeof id !== "string") return;
  let url;
  try {
    url = new URL(href, self.location.origin);
  } catch {
    return;
  }
  if (
    url.origin !== self.location.origin ||
    url.protocol !== self.location.protocol ||
    url.pathname.startsWith("//")
  )
    return;
  notification.close();
  for (const client of await windows()) {
    try {
      // A suspended page may only process its message once focused. Never open
      // a second window if the router accepted the click but focus was denied.
      const hidden = client.visibilityState === "hidden";
      if (hidden) await client.focus().catch(() => undefined);
      if (await deliver(client, { type: "t3-open", id, tag: notification.tag, href: url.href })) {
        if (!hidden) await client.focus().catch(() => undefined);
        return;
      }
    } catch {
      // The window may have closed since matchAll.
    }
  }
  await self.clients.openWindow(url.href);
}

self.addEventListener("notificationclick", (event) => {
  event.waitUntil(openNotification(event.notification));
});

self.addEventListener("notificationclose", (event) => {
  const { tag, data } = event.notification;
  event.waitUntil(
    windows().then((clients) => {
      for (const client of clients) client.postMessage({ type: "t3-close", tag, id: data?.id }, []);
    }),
  );
});
