// Runs before checkout of the upstream sources or installation of any dependencies.
const { execFileSync } = require("node:child_process");
const { readFileSync } = require("node:fs");

const stable = /^v(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)$/;
const sha = /^[0-9a-f]{40}$/;
const query = `
  query($custom: String!, $cursor: String) {
    upstream: repository(owner: "pingdotgg", name: "t3code") {
      releases(first: 100, after: $cursor, orderBy: {field: CREATED_AT, direction: DESC}) {
        nodes { tagName tagCommit { oid } isPrerelease isDraft publishedAt }
        pageInfo { hasNextPage endCursor }
      }
    }
    fork: repository(owner: "luooofan", name: "t3code") {
      release(tagName: $custom) {
        isDraft isPrerelease description
        releaseAssets(first: 10) { nodes { name size } }
      }
    }
  }`;

function compare(a, b) {
  return a.tagName.localeCompare(b.tagName, "en", { numeric: true });
}

function published(release, head) {
  return (
    release &&
    !release.isDraft &&
    !release.isPrerelease &&
    release.description?.includes(`Built from \`${head}\``) &&
    ["t3code-web.zip", "update-frontend.sh"].every((name) =>
      release.releaseAssets.nodes.some((asset) => asset.name === name && asset.size > 0),
    )
  );
}

function plan(base, commit, head, sync) {
  let cursor;
  const releases = [];
  do {
    const args = ["api", "graphql", "-f", `query=${query}`, "-f", `custom=${base}-custom`];
    if (cursor) args.push("-f", `cursor=${cursor}`);
    const { upstream, fork } = JSON.parse(execFileSync("gh", args, { encoding: "utf8" })).data;
    const { nodes, pageInfo } = upstream.releases;
    releases.push(
      ...nodes.filter(
        (r) => r.publishedAt && !r.isDraft && !r.isPrerelease && stable.test(r.tagName),
      ),
    );
    const current = releases.find((r) => r.tagName === base);
    if (current) {
      if (current.tagCommit?.oid !== commit) throw new Error(`Upstream tag ${base} moved`);
      // Repair an interrupted publication before advancing to the next desktop version.
      if (!sync || !published(fork.release, head)) return current;
      return releases.sort(compare).find((r) => compare(r, current) > 0);
    }
    cursor = pageInfo.hasNextPage && pageInfo.endCursor;
  } while (cursor);
  throw new Error(`No published stable upstream release for ${base}`);
}

const [base, commit] = readFileSync(".github/custom-frontend-base", "utf8").trim().split(/\s+/);
if (!stable.test(base) || !sha.test(commit)) throw new Error("Invalid custom frontend base");
const head = execFileSync("git", ["rev-parse", "HEAD"], { encoding: "utf8" }).trim();
const target = plan(base, commit, head, process.env.GITHUB_REF === "refs/heads/main");
if (target) {
  if (!sha.test(target.tagCommit?.oid)) throw new Error(`Missing commit for ${target.tagName}`);
  console.log(`head=${head}`);
  console.log(`tag=${target.tagName}`);
  console.log(`commit=${target.tagCommit.oid}`);
  console.log(`version=${target.tagName.slice(1)}`);
} else {
  console.error(`${base}-custom is up to date.`);
}
