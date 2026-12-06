#!/usr/bin/env node
"use strict";

const fs = require("fs");
const { spawnSync } = require("child_process");
const { binaryPath, downloadAndExtract } = require("../scripts/install");

async function main() {
  let bin = binaryPath();
  if (!fs.existsSync(bin)) {
    try {
      bin = await downloadAndExtract();
    } catch (err) {
      // Fallback to a globally installed `briefmap` binary on PATH if offline
      const fallback = process.platform === "win32" ? "briefmap.exe" : "briefmap";
      const probe = spawnSync(fallback, ["version"], { stdio: "ignore" });
      if (probe.status === 0) {
        bin = fallback;
      } else {
        console.error(`[briefmap] failed to download binary: ${err.message}`);
        console.error(`Install directly with Go: go install github.com/itconnect-ai/briefmap/cmd/briefmap@latest`);
        process.exit(1);
      }
    }
  }

  const res = spawnSync(bin, process.argv.slice(2), {
    stdio: "inherit",
    windowsHide: false,
  });
  if (res.error) {
    console.error(`[briefmap] exec failed: ${res.error.message}`);
    process.exit(1);
  }
  process.exit(res.status ?? 0);
}

main();
