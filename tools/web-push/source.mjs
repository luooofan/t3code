import { serverOrigin } from "./storage.mjs";

export async function request(origin, path, headers = {}, method = "GET") {
  const response = await fetch(new URL(path, origin), {
    headers,
    method,
    redirect: "error",
    signal: AbortSignal.timeout(8000),
  });
  if (!response.ok) throw new Error("T3 request failed");
  return response.json();
}

export async function identify(origin) {
  const data = await request(origin, "/.well-known/t3/environment");
  if (!data.environmentId || data.orchestrationProtocolVersion !== 2)
    throw new Error("Unsupported T3 environment");
  return data.environmentId;
}

export async function checkReader(origin, token) {
  const headers = { authorization: "Bearer " + token };
  const session = await request(origin, "/api/auth/session", headers);
  const scopes = session.permissions ?? session.scopes;
  if (
    !session.authenticated ||
    scopes?.length !== 2 ||
    !scopes.includes("orchestration:read") ||
    !scopes.includes("access:read")
  ) {
    throw new Error("Issue a token with only orchestration:read and access:read");
  }
  return headers;
}

const streams = ["subscribeAuthAccess", "subscribeServerConfig", "orchestration.subscribeShell"];

// T3's Effect RPC JSON protocol. Deliberately request full v2 rows, no compact IDs or patches.
export function connect(config, delivery) {
  let stopped = false;
  let retry = 1000;
  let timer;
  let close;
  async function start() {
    let socket;
    let watchdog;
    let ping;
    let ended = false;
    const disconnect = () => {
      if (ended) return;
      ended = true;
      clearInterval(ping);
      clearTimeout(watchdog);
      delivery.disconnect();
      socket?.close();
      if (stopped) return;
      console.warn(
        "T3 connection unavailable. Check the local server, environment and reader session. Retrying.",
      );
      timer = setTimeout(start, retry);
      retry = Math.min(retry * 2, 30_000);
    };
    close = disconnect;
    try {
      const origin = serverOrigin(config);
      if ((await identify(origin)) !== config.environmentId) throw new Error("Environment changed");
      const headers = await checkReader(origin, config.token);
      const { ticket } = await request(origin, "/api/auth/websocket-ticket", headers, "POST");
      if (ended) return;
      const url = new URL("/ws?orchestrationProtocol=2", origin);
      url.protocol = url.protocol === "https:" ? "wss:" : "ws:";
      url.searchParams.set("wsTicket", ticket);
      socket = new WebSocket(url);
      const send = (data) => socket.send(JSON.stringify(data));
      const arm = () => {
        clearTimeout(watchdog);
        watchdog = setTimeout(disconnect, 50_000);
      };
      arm();
      socket.onclose = socket.onerror = disconnect;
      socket.onopen = () => {
        streams.forEach((tag, i) =>
          send({ _tag: "Request", id: String(i), tag, headers: [], payload: {} }),
        );
        ping = setInterval(() => {
          if (socket.readyState === WebSocket.OPEN) send({ _tag: "Ping" });
        }, 18_000);
      };
      socket.onmessage = (message) => {
        if (ended) return;
        try {
          const data = JSON.parse(message.data);
          if (data._tag === "Pong") {
            if (delivery.ready()) arm();
            return;
          }
          if (data._tag !== "Chunk") return disconnect();
          const stream = streams[Number(data.requestId)];
          const before = delivery.ready();
          for (const item of data.values) delivery.ingest(stream, item);
          send({ _tag: "Ack", requestId: data.requestId });
          if (!before && delivery.ready()) {
            console.info("T3 listener ready");
            retry = 1000;
            arm();
          }
        } catch {
          disconnect();
        }
      };
    } catch {
      disconnect();
    }
  }
  void start();
  return () => {
    stopped = true;
    clearTimeout(timer);
    close?.();
  };
}
