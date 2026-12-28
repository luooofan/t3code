const { test } = require("node:test");
const assert = require("node:assert/strict");
const fs = require("node:fs");
const os = require("node:os");
const path = require("node:path");
const cp = require("node:child_process");
const { create, published } = require("./custom-bundle.cjs");
function fixture(t) {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), "custom-"));
  t.after(() => fs.rmSync(dir, { recursive: true, force: true }));
  const commit = "b".repeat(40),
    version = "0.1.18";
  for (const name of ["t3code-web.zip", "t3code-web-push.zip", "update-frontend.sh"])
    fs.writeFileSync(path.join(dir, name), name);
  const digest = create(dir, version, commit);
  const name = "t3code-deployment.json";
  const bytes = fs.readFileSync(path.join(dir, name));
  const release = {
    tag_name: "v0.1.18-custom",
    body: "Built from `" + commit + "`\nDeployment " + digest,
    assets: [...JSON.parse(bytes).assets, { name, digest, size: bytes.length, id: 42 }],
  };
  return { dir, bytes, commit, version, release };
}
test("completion requires the actual build and every asset, even with an old tag target", (t) => {
  const { version, commit, release, bytes } = fixture(t);
  const valid = (r, raw = bytes) => published(r, version, commit, () => raw);
  assert.ok(valid({ ...release, target_commitish: "old" }));
  for (const asset of release.assets) {
    assert.ok(!valid({ ...release, assets: release.assets.filter((a) => a !== asset) }));
    assert.ok(
      !valid({
        ...release,
        assets: release.assets.map((a) => (a !== asset ? a : { ...a, size: a.size + 1 })),
      }),
    );
  }
  assert.ok(!valid(release, Buffer.from("wrong")));
  assert.ok(!valid({ ...release, body: release.body.replace(commit, "a".repeat(40)) }));
});
test("direct publish, repair before promotion, then migrate to next stable", (t) => {
  const { dir, commit, release, bytes } = fixture(t);
  fs.mkdirSync(path.join(dir, ".github"));
  fs.writeFileSync(path.join(dir, ".github/custom-frontend-base"), "v0.1.18 " + "c".repeat(40));
  const script = path.resolve(__dirname, "custom-frontend-plan.cjs");
  for (const [branch, missing, expected] of [
    ["custom/actions", false, "0.1.18"],
    ["main", true, "0.1.18"],
    ["main", false, "0.1.19"],
  ]) {
    const answer = {
      data: {
        upstream: {
          releases: {
            nodes: ["18", "19"].map((n) => ({
              tagName: "v0.1." + n,
              tagCommit: { oid: "c".repeat(40) },
              publishedAt: "today",
            })),
            pageInfo: { hasNextPage: false },
          },
        },
      },
    };
    const preload = path.join(dir, "fake.cjs");
    const r = structuredClone(release);
    if (missing) r.assets.shift();
    fs.writeFileSync(
      preload,
      `require("node:child_process").execFileSync=(bin,args)=> {
 if(bin==="git")return "${commit}";
 if(args[1]==="graphql") return ${JSON.stringify(JSON.stringify(answer))};
 if(args[1].endsWith("/42"))return Buffer.from("${bytes.toString("base64")}","base64");
 return ${JSON.stringify(JSON.stringify(r))};
 };`,
    );
    const plan = cp.execFileSync(process.execPath, ["--require", preload, script], {
      cwd: dir,
      env: { GITHUB_REF: "refs/heads/" + branch },
      encoding: "utf8",
    });
    assert.ok(plan.includes("version=" + expected));
  }
});
