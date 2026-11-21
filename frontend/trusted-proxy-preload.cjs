// Preloaded by Node.js before Next.js starts:
//   node --require ./trusted-proxy-preload.cjs server.js
//
// Why this is needed:
// Next.js 15.1.6 rewrites() (next/dist/server/lib/router-utils/proxy-request.js) instantiates
// http-proxy without `xfwd: true`. Without this hook, rewrites() either omits X-Forwarded-For
// (causing all requests at Go API to share the Next.js container IP) or forwards a client-spoofed
// X-Forwarded-For header verbatim.
//
// This hook runs at the Node.js http.Server 'request' event boundary and overwrites
// X-Forwarded-For and X-Real-IP with the kernel TCP socket peer address (req.socket.remoteAddress).
"use strict";

const http = require("node:http");

function normalizePeerIP(raw) {
  if (!raw || typeof raw !== "string") {
    return "";
  }
  const trimmed = raw.trim();
  return trimmed.toLowerCase().startsWith("::ffff:") ? trimmed.slice(7) : trimmed;
}

const origEmit = http.Server.prototype.emit;
http.Server.prototype.emit = function patchedEmit(event, req, res, ...rest) {
  if (event === "request" && req && req.headers && req.socket) {
    const peerIP = normalizePeerIP(req.socket.remoteAddress);
    delete req.headers["forwarded"];
    delete req.headers["x-real-ip"];
    if (peerIP) {
      req.headers["x-forwarded-for"] = peerIP;
      req.headers["x-real-ip"] = peerIP;
    } else {
      delete req.headers["x-forwarded-for"];
    }
  }
  return origEmit.call(this, event, req, res, ...rest);
};
