import * as NodeFS from "node:fs";
import * as NodePath from "node:path";
import { initialize, loadState, serverOrigin } from "./storage.mjs";
import { checkReader, connect, identify } from "./source.mjs";
import { createDelivery } from "./delivery.mjs";
import { createApi } from "./api.mjs";

process.umask(0o077);
const [mode, directory] = process.argv.slice(2);
if (!directory || !["init", "serve"].includes(mode)) {
  throw new Error("Usage: node main.mjs init|serve PRIVATE_DIRECTORY");
}
const dir = NodePath.resolve(directory);
if (mode === "init") {
  const env = process.env;
  const target = env.T3_RUNTIME_FILE
    ? { runtime: NodePath.resolve(env.T3_RUNTIME_FILE) }
    : { server: env.T3_SERVER_ORIGIN };
  const server = serverOrigin(target);
  const token = NodeFS.readFileSync(0, "utf8").trim();
  const environmentId = await identify(server);
  await checkReader(server, token);
  initialize(
    dir,
    {
      ...target,
      origin: env.T3_PUSH_ORIGIN,
      port: Number(env.T3_PUSH_PORT),
      contact: env.T3_PUSH_CONTACT,
      environmentId,
    },
    token,
  );
  console.log("Initialized Web Push. Keep the private directory out of your web root and Git.");
} else {
  const state = loadState(dir);
  const delivery = createDelivery(state);
  const api = createApi(state, delivery);
  api.listen(state.config.port, "127.0.0.1", () => {
    const stop = connect(state.config, delivery);
    for (const signal of ["SIGINT", "SIGTERM"])
      process.once(signal, () => {
        stop();
        api.close();
      });
  });
}
