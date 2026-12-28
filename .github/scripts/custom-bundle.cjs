const { createHash } = require("node:crypto");
const { readFileSync, writeFileSync } = require("node:fs");
const { join } = require("node:path");
const { execFileSync } = require("node:child_process");
const names = ["t3code-web.zip", "t3code-web-push.zip", "update-frontend.sh"];
const manifest = "t3code-deployment.json";
const digest = (bytes) => "sha256:" + createHash("sha256").update(bytes).digest("hex");

function create(dir, version, commit) {
  if (!/^\d+\.\d+\.\d+$/.test(version) || !/^[a-f0-9]{40}$/.test(commit))
    throw Error("Invalid source");
  const assets = names.map((name) => {
    const data = readFileSync(join(dir, name));
    if (!data.length) throw Error("Empty asset");
    return { name, size: data.length, digest: digest(data) };
  });
  const data = Buffer.from(JSON.stringify({ schema: 1, version, commit, assets }, null, 2) + "\n");
  writeFileSync(join(dir, manifest), data);
  return digest(data);
}

function published(release, version, head, fetchManifest) {
  if (
    !release ||
    release.draft ||
    release.prerelease ||
    release.tag_name !== "v" + version + "-custom" ||
    !release.body?.includes("Built from `" + head + "`")
  )
    return false;
  const asset = release.assets.find((a) => a.name === manifest);
  if (!asset || asset.size > 65536 || !release.body.includes("Deployment " + asset.digest))
    return false;
  const bytes = fetchManifest(asset);
  if (bytes.length !== asset.size || digest(bytes) !== asset.digest) return false;
  let data;
  try {
    data = JSON.parse(bytes);
  } catch {
    return false;
  }
  return (
    data?.schema === 1 &&
    data.commit === head &&
    data.version === version &&
    data.assets?.length === names.length &&
    names.every((name) => {
      const file = release.assets.find((a) => a.name === name);
      return (
        file?.size > 0 &&
        /^sha256:[a-f0-9]{64}$/.test(file.digest) &&
        data.assets.some((a) => a.name === name && a.size === file.size && a.digest === file.digest)
      );
    })
  );
}

function complete(version, head) {
  const api = (...args) =>
    execFileSync("gh", ["api", ...args], { stdio: ["ignore", "pipe", "pipe"] });
  const base = "repos/luooofan/t3code/releases/";
  try {
    const release = JSON.parse(api(base + "tags/v" + version + "-custom"));
    return published(release, version, head, (asset) =>
      api(base + "assets/" + asset.id, "-H", "Accept: application/octet-stream"),
    );
  } catch (e) {
    if (String(e.stderr).includes("HTTP 404")) return false;
    throw e;
  }
}
module.exports = { create, published, complete };
if (require.main === module) {
  const [, , mode, version, head, dir] = process.argv;
  if (mode === "create") console.log(create(dir, version, head));
  else if (mode !== "verify" || !complete(version, head)) throw Error("Incomplete publication");
}
