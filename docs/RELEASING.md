# Releasing `briefmap`

## 1. Automated Cross-Platform GitHub Release (GoReleaser)

Tagging and pushing `vX.Y.Z` automatically triggers `.github/workflows/release.yml`, which runs all tests and builds zero-CGO static binaries for Linux, macOS, and Windows (`amd64` + `arm64`) with `checksums.txt`.

```bash
# 1. Update version in cmd/briefmap/main.go and npm/package.json
git add -A
git commit -m "chore: bump version to v0.3.0"

# 2. Push tag to trigger GitHub Actions Release workflow
git tag -a v0.3.0 -m "Release v0.3.0"
git push origin main --tags
```

## 2. Publishing the Optional `npx` Wrapper (`briefmap`)

Once the GitHub Release assets for `vX.Y.Z` are published:

```bash
cd npm
npm login
npm publish
```

Users can then run `briefmap` or register its MCP server with zero Go installation:

```bash
npx -y briefmap map --dir /path/to/docs
```
