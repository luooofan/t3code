import * as NodePath from "node:path";

if (!process.argv[2]) throw new Error("Usage: node launch-agent.mjs PRIVATE_DIRECTORY");
const directory = NodePath.resolve(process.argv[2]);
const xml = (value) =>
  value.replaceAll("&", "&amp;").replaceAll("<", "&lt;").replaceAll(">", "&gt;");
// Only file paths go into the plist. The token and VAPID key stay in the private directory.
const args = [process.execPath, NodePath.join(import.meta.dirname, "main.mjs"), "serve", directory];
console.log(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>local.t3code.web-push</string>
  <key>ProgramArguments</key>
  <array>
    ${args.map((arg) => "<string>" + xml(arg) + "</string>").join("\n    ")}
  </array>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>ThrottleInterval</key><integer>15</integer>
  <key>StandardOutPath</key><string>${xml(NodePath.join(directory, "push.log"))}</string>
  <key>StandardErrorPath</key><string>${xml(NodePath.join(directory, "push.log"))}</string>
</dict>
</plist>`);
