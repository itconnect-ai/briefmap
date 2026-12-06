# Releasing `briefmap`

## 1. One-Time npm Trusted Publishing (OIDC) Setup

In your npm package settings at **https://www.npmjs.com/package/briefmap/access** → **Trusted Publisher** → **GitHub Actions**, configure:

| Field | Value |
| :--- | :--- |
| **Organization or user** | `itconnect-ai` |
| **Repository** | `briefmap` |
| **Workflow filename** | `release.yml` |
| **Environment name** | *(leave blank)* |

Once linked, no `NPM_TOKEN` secret is required in GitHub Actions—`release.yml` authenticates via short-lived OIDC tokens and publishes with cryptographic provenance (`--provenance`).

---

## 2. Publishing a New Version (Fully Automated)

Tagging and pushing `vX.Y.Z` automatically triggers `.github/workflows/release.yml`, which:
1. Runs all Go unit/integration tests.
2. Uses **GoReleaser** to build and upload zero-CGO static binaries for Linux, macOS, and Windows (`amd64` + `arm64`) plus `checksums.txt` to GitHub Releases.
3. Syncs `npm/package.json` version, `README.md`, and `LICENSE`, then publishes `briefmap@X.Y.Z` to npm via **OIDC Trusted Publishing**.

```bash
# 1. Update fallback version in cmd/briefmap/main.go and npm/package.json
git add -A
git commit -m "chore: bump version to v0.3.1"

# 2. Push tag — triggers both GitHub Release binaries and npm publish automatically
git tag -a v0.3.1 -m "Release v0.3.1"
git push origin main --tags
```

Users worldwide can immediately run:

```bash
npx -y briefmap map --dir /path/to/docs
```
