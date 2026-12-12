# Custom frontend releases for luooofan/t3code

[Sync custom frontend](https://github.com/luooofan/t3code/actions/workflows/custom-frontend-sync.yml) runs hourly from the default branch, `main`. Use **Run workflow** on `main` for an immediate check. Keep this small caller when syncing the fork. All other custom frontend files live on `custom/actions`.

Each check takes the next published stable `vX.Y.Z` after the tag and commit in `.github/custom-frontend-base`. It reapplies the fork's changes to that snapshot with Git's three-way merge, preserving the fork's workflows. GitHub's built-in token cannot update those workflows. No personal token is needed.

The build uses the desktop version, boots in Chromium, checks both custom Actions surfaces in the bundle and validates the ZIP. Only a matching source tree can advance `custom/actions`. A direct push rebuilds the recorded version. A failed publication is retried before the next upgrade. The Mac updater continues to use `vX.Y.Z-custom/t3code-web.zip` with `index.html` at the root.

## If a run fails

Check the failed step in Actions. Transient failures retry at the next check. A tag that changed commit needs investigation before editing the recorded base.

For a conflict, use a fresh clone of `custom/actions`. Copy the tag and commit from **Select published stable release** and run the following with those values.

```sh
bash .github/scripts/custom-frontend-upgrade.sh "$TAG" "$COMMIT"
git status
```

Resolve conflicts and stage the fixes. If Git could not apply the patch at all, recover the missing customizations from `HEAD`. Check the staged base, updater, CI files and both Actions surfaces before committing. Push the complete resolution to `custom/actions`. Future upgrades carry the resolution forward automatically.
