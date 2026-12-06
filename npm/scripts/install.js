#!/usr/bin/env node
"use strict";

const fs = require("fs");
const path = require("path");
const { spawnSync } = require("child_process");

const pkg = require("../package.json");
const REPO = "itconnect-ai/briefmap";
const VENDOR_DIR = path.join(__dirname, "..", "vendor");

function resolveTarget() {
  const osMap = {
    win32: "windows",
    darwin: "darwin",
    linux: "linux",
  };
  const archMap = {
    x64: "amd64",
    arm64: "arm64",
  };
  const goos = osMap[process.platform];
  const goarch = archMap[process.arch];
  if (!goos || !goarch) {
    throw new Error(`Unsupported platform/arch: ${process.platform}/${process.arch}`);
  }
  const ext = goos === "windows" ? "zip" : "tar.gz";
  const binName = goos === "windows" ? "briefmap.exe" : "briefmap";
  const archive = `briefmap_${pkg.version}_${goos}_${goarch}.${ext}`;
  const url = `https://github.com/${REPO}/releases/download/v${pkg.version}/${archive}`;
  return { goos, goarch, ext, binName, archive, url };
}

function binaryPath() {
  const { binName } = resolveTarget();
  return path.join(VENDOR_DIR, binName);
}

async function downloadAndExtract() {
  const target = resolveTarget();
  const destBin = path.join(VENDOR_DIR, target.binName);
  if (fs.existsSync(destBin)) {
    return destBin;
  }

  fs.mkdirSync(VENDOR_DIR, { recursive: true });
  const archivePath = path.join(VENDOR_DIR, target.archive);

  const res = await fetch(target.url, { redirect: "follow" });
  if (!res.ok) {
    throw new Error(`Download failed (${res.status}) from ${target.url}`);
  }
  const buf = Buffer.from(await res.arrayBuffer());
  fs.writeFileSync(archivePath, buf);

  // Extract using native tar (available on Linux, macOS, and Windows 10/11)
  const extract = spawnSync("tar", ["-xf", archivePath, "-C", VENDOR_DIR, target.binName], {
    stdio: "pipe",
  });
  if (extract.status !== 0 && target.goos === "windows") {
    // Fallback to PowerShell Expand-Archive on Windows if tar fails
    const ps = spawnSync(
      "powershell",
      [
        "-NoProfile",
        "-Command",
        `Expand-Archive -Force -Path '${archivePath}' -DestinationPath '${VENDOR_DIR}'`,
      ],
      { stdio: "pipe" }
    );
    if (ps.status !== 0) {
      throw new Error(`Failed to extract ${target.archive}: ${ps.stderr?.toString() || ""}`);
    }
  } else if (extract.status !== 0) {
    throw new Error(`Failed to extract ${target.archive}: ${extract.stderr?.toString() || ""}`);
  }

  try {
    fs.unlinkSync(archivePath);
  } catch (_) {}

  if (!fs.existsSync(destBin)) {
    throw new Error(`Extracted archive did not contain ${target.binName}`);
  }
  if (target.goos !== "windows") {
    fs.chmodSync(destBin, 0o755);
  }
  return destBin;
}

module.exports = { binaryPath, downloadAndExtract };

if (require.main === module) {
  downloadAndExtract().catch((err) => {
    console.warn(`[briefmap postinstall] skipped binary download (${err.message}). Will retry on first run or fall back to PATH.`);
  });
}
