package controller

import (
	"strings"

	"github.com/itihey/tikuAdapter/internal/service"
)

// buildPublicScriptHTA generates a self-contained Win7 / legacy-Windows HTA
// (mshta.exe) launcher for an already-validated start address.
//
// Security invariants:
//   - GET .../payload.hta never embeds tokens, keys, or authorization uses.
//   - Uses WinHttp.WinHttpRequest.5.1 with Option(6)=false (redirects disabled)
//     and opportunistic Win7 TLS 1.2 Option(9)=0x0A80.
//   - Parses JSON with a strict recursive-descent parser (never eval()).
//   - Enforces the 64 MiB download cap and ADODB.Stream adSaveCreateNotExist(1).
//   - Verifies SHA-256 via certutil.exe with a chunked MSXML2.DOMDocument
//     bin.hex + pure-JScript SHA-256 fallback; never skips verification.
//   - Passes CXPLUS_SCRIPT_BOOTSTRAP_B64 only via the child PROCESS environment
//     and cleans it up in finally.
func buildPublicScriptHTA(startAddress string, allowHTTP bool) string {
	if !service.ScriptHTAAddressAllowed(startAddress, allowHTTP) ||
		strings.ContainsAny(startAddress, "'\"\\<>`\r\n\t &") {
		return ""
	}
	return `<!DOCTYPE html>
<html>
<head>
<meta http-equiv="Content-Type" content="text/html; charset=utf-8">
<title>TiKuHelper Launcher</title>
<HTA:APPLICATION ID="tikuHtaLauncher" APPLICATIONNAME="TiKuHelper Launcher" BORDER="none" CAPTION="no" SHOWINTASKBAR="no" SYSMENU="no" WINDOWSTATE="minimize" SCROLL="no" SINGLEINSTANCE="no" />
<script language="JScript">
(function () {
  var START_URL = "` + startAddress + `";
  var START_HEADER = "` + service.ScriptStartHeader + `";
  var START_VALUE = "` + service.ScriptStartHeaderValue + `";
  var FORMAT_HEADER = "` + service.ScriptFormatHeader + `";
  var FORMAT_HTA = "` + service.ScriptFormatHTA + `";
  var MAX_EXE_BYTES = 67108864;

  try {
    window.resizeTo(0, 0);
    window.moveTo(-32000, -32000);
  } catch (e) {}

  function parseJSON(text) {
    var i = 0;
    var n = text.length;
    function skipWS() {
      while (i < n) {
        var c = text.charCodeAt(i);
        if (c === 32 || c === 9 || c === 10 || c === 13) { i++; } else { break; }
      }
    }
    function parseStr() {
      if (text.charAt(i) !== '"') { throw new Error("JSON string expected"); }
      i++;
      var out = "";
      while (i < n) {
        var ch = text.charAt(i++);
        if (ch === '"') { return out; }
        if (ch === "\\") {
          if (i >= n) { throw new Error("Unexpected end in string"); }
          var esc = text.charAt(i++);
          if (esc === '"' || esc === "\\" || esc === "/") { out += esc; }
          else if (esc === "b") { out += "\b"; }
          else if (esc === "f") { out += "\f"; }
          else if (esc === "n") { out += "\n"; }
          else if (esc === "r") { out += "\r"; }
          else if (esc === "t") { out += "\t"; }
          else if (esc === "u") {
            var hex = text.substr(i, 4);
            if (!/^[0-9a-fA-F]{4}$/.test(hex)) { throw new Error("Invalid unicode escape"); }
            out += String.fromCharCode(parseInt(hex, 16));
            i += 4;
          } else {
            throw new Error("Invalid escape");
          }
        } else {
          out += ch;
        }
      }
      throw new Error("Unterminated string");
    }
    function parseVal() {
      skipWS();
      if (i >= n) { throw new Error("Unexpected end of JSON"); }
      var ch = text.charAt(i);
      if (ch === '"') { return parseStr(); }
      if (ch === "{") {
        i++;
        var obj = {};
        skipWS();
        if (text.charAt(i) === "}") { i++; return obj; }
        while (true) {
          skipWS();
          var key = parseStr();
          skipWS();
          if (text.charAt(i++) !== ":") { throw new Error("Colon expected"); }
          obj[key] = parseVal();
          skipWS();
          var sep = text.charAt(i++);
          if (sep === "}") { return obj; }
          if (sep !== ",") { throw new Error("Comma expected"); }
        }
      }
      if (ch === "[") {
        i++;
        var arr = [];
        skipWS();
        if (text.charAt(i) === "]") { i++; return arr; }
        while (true) {
          arr.push(parseVal());
          skipWS();
          var asep = text.charAt(i++);
          if (asep === "]") { return arr; }
          if (asep !== ",") { throw new Error("Comma expected"); }
        }
      }
      if (text.substr(i, 4) === "true") { i += 4; return true; }
      if (text.substr(i, 5) === "false") { i += 5; return false; }
      if (text.substr(i, 4) === "null") { i += 4; return null; }
      var m = /^-?(?:0|[1-9]\d*)(?:\.\d+)?(?:[eE][+-]?\d+)?/.exec(text.slice(i));
      if (m) { i += m[0].length; return parseFloat(m[0]); }
      throw new Error("Unexpected JSON token");
    }
    var val = parseVal();
    skipWS();
    if (i !== n) { throw new Error("Trailing JSON content"); }
    return val;
  }

  function extractErrorMessage(body, fallback) {
    try {
      var parsed = parseJSON(body);
      if (parsed && typeof parsed.message === "string" && parsed.message.length > 0) {
        return parsed.message;
      }
    } catch (e) {}
    return fallback;
  }

  function httpSend(method, url, headers, recvTimeoutMs) {
    var req = new ActiveXObject("WinHttp.WinHttpRequest.5.1");
    req.SetTimeouts(30000, 30000, 30000, recvTimeoutMs);
    req.Option(6) = false;
    try { req.Option(9) = 0x0A80; } catch (e) {}
    req.Open(method, url, false);
    for (var k in headers) {
      if (headers.hasOwnProperty(k)) {
        req.SetRequestHeader(k, headers[k]);
      }
    }
    if (method === "POST") {
      req.Send("");
    } else {
      req.Send();
    }
    return req;
  }

  function randomHex32() {
    try {
      var g = new ActiveXObject("Scriptlet.TypeLib").Guid;
      var cleaned = String(g).replace(/[^0-9a-fA-F]/g, "").toLowerCase();
      if (cleaned.length >= 32) { return cleaned.substr(0, 32); }
    } catch (e) {}
    var out = "";
    var chars = "0123456789abcdef";
    for (var i = 0; i < 32; i++) {
      out += chars.charAt(Math.floor(Math.random() * 16));
    }
    return out;
  }

  function rotr(x, n) { return (x >>> n) | (x << (32 - n)); }

  function createSHA256() {
    var K = [
      0x428a2f98,0x71374491,0xb5c0fbcf,0xe9b5dba5,0x3956c25b,0x59f111f1,0x923f82a4,0xab1c5ed5,
      0xd807aa98,0x12835b01,0x243185be,0x550c7dc3,0x72be5d74,0x80deb1fe,0x9bdc06a7,0xc19bf174,
      0xe49b69c1,0xefbe4786,0x0fc19dc6,0x240ca1cc,0x2de92c6f,0x4a7484aa,0x5cb0a9dc,0x76f988da,
      0x983e5152,0xa831c66d,0xb00327c8,0xbf597fc7,0xc6e00bf3,0xd5a79147,0x06ca6351,0x14292967,
      0x27b70a85,0x2e1b2138,0x4d2c6dfc,0x53380d13,0x650a7354,0x766a0abb,0x81c2c92e,0x92722c85,
      0xa2bfe8a1,0xa81a664b,0xc24b8b70,0xc76c51a3,0xd192e819,0xd6990624,0xf40e3585,0x106aa070,
      0x19a4c116,0x1e376c08,0x2748774c,0x34b0bcb5,0x391c0cb3,0x4ed8aa4a,0x5b9cca4f,0x682e6ff3,
      0x748f82ee,0x78a5636f,0x84c87814,0x8cc70208,0x90befffa,0xa4506ceb,0xbef9a3f7,0xc67178f2
    ];
    var H = [0x6a09e667,0xbb67ae85,0x3c6ef372,0xa54ff53a,0x510e527f,0x9b05688c,0x1f83d9ab,0x5be0cd19];
    var buf = [];
    var totalLen = 0;
    var W = new Array(64);
    function compress(block, offset) {
      var i, a = H[0], b = H[1], c = H[2], d = H[3], e = H[4], f = H[5], g = H[6], h = H[7];
      for (i = 0; i < 16; i++) {
        var j = offset + i * 4;
        W[i] = ((block[j] << 24) | (block[j + 1] << 16) | (block[j + 2] << 8) | block[j + 3]) >>> 0;
      }
      for (i = 16; i < 64; i++) {
        var s0 = rotr(W[i - 15], 7) ^ rotr(W[i - 15], 18) ^ (W[i - 15] >>> 3);
        var s1 = rotr(W[i - 2], 17) ^ rotr(W[i - 2], 19) ^ (W[i - 2] >>> 10);
        W[i] = (W[i - 16] + s0 + W[i - 7] + s1) >>> 0;
      }
      for (i = 0; i < 64; i++) {
        var S1 = rotr(e, 6) ^ rotr(e, 11) ^ rotr(e, 25);
        var ch = (e & f) ^ ((~e) & g);
        var temp1 = (h + S1 + ch + K[i] + W[i]) >>> 0;
        var S0 = rotr(a, 2) ^ rotr(a, 13) ^ rotr(a, 22);
        var maj = (a & b) ^ (a & c) ^ (b & c);
        var temp2 = (S0 + maj) >>> 0;
        h = g; g = f; f = e; e = (d + temp1) >>> 0;
        d = c; c = b; b = a; a = (temp1 + temp2) >>> 0;
      }
      H[0] = (H[0] + a) >>> 0; H[1] = (H[1] + b) >>> 0; H[2] = (H[2] + c) >>> 0; H[3] = (H[3] + d) >>> 0;
      H[4] = (H[4] + e) >>> 0; H[5] = (H[5] + f) >>> 0; H[6] = (H[6] + g) >>> 0; H[7] = (H[7] + h) >>> 0;
    }
    return {
      updateHex: function (hex) {
        var len = hex.length;
        for (var i = 0; i + 1 < len; i += 2) {
          buf.push(parseInt(hex.substr(i, 2), 16));
          totalLen++;
          if (buf.length === 64) { compress(buf, 0); buf = []; }
        }
      },
      digestHex: function () {
        var bitLo = (totalLen * 8) >>> 0;
        var bitHi = Math.floor(totalLen / 536870912) >>> 0;
        buf.push(0x80);
        while (buf.length % 64 !== 56) { buf.push(0); }
        buf.push((bitHi >>> 24) & 255, (bitHi >>> 16) & 255, (bitHi >>> 8) & 255, bitHi & 255);
        buf.push((bitLo >>> 24) & 255, (bitLo >>> 16) & 255, (bitLo >>> 8) & 255, bitLo & 255);
        for (var off = 0; off < buf.length; off += 64) { compress(buf, off); }
        var out = "";
        for (var k = 0; k < 8; k++) {
          var part = H[k].toString(16);
          while (part.length < 8) { part = "0" + part; }
          out += part;
        }
        return out;
      }
    };
  }

  function sha256Certutil(shell, fso, tempDir, exePath) {
    var winDir = shell.ExpandEnvironmentStrings("%SystemRoot%");
    var certutil = winDir + "\\System32\\certutil.exe";
    if (!fso.FileExists(certutil)) { return ""; }
    var outPath = tempDir + "\\tikuhelper-" + randomHex32() + ".sha";
    try {
      var rc = shell.Run('cmd.exe /c ""' + certutil + '" -hashfile "' + exePath + '" SHA256 > "' + outPath + '""', 0, true);
      if (rc !== 0 || !fso.FileExists(outPath)) { return ""; }
      var ts = fso.OpenTextFile(outPath, 1, false);
      var text = "";
      try { text = ts.ReadAll(); } finally { ts.Close(); }
      var lines = text.split(/\r?\n/);
      for (var i = 0; i < lines.length; i++) {
        var compact = lines[i].replace(/\s+/g, "").toLowerCase();
        if (/^[0-9a-f]{64}$/.test(compact)) { return compact; }
      }
      return "";
    } catch (e) {
      return "";
    } finally {
      try { if (fso.FileExists(outPath)) { fso.DeleteFile(outPath, true); } } catch (e2) {}
    }
  }

  function sha256Fallback(exePath) {
    var stream = new ActiveXObject("ADODB.Stream");
    var xml = new ActiveXObject("MSXML2.DOMDocument");
    var hasher = createSHA256();
    stream.Type = 1;
    stream.Open();
    try {
      stream.LoadFromFile(exePath);
      while (!stream.EOS) {
        var chunk = stream.Read(65536);
        var node = xml.createElement("b");
        node.dataType = "bin.hex";
        node.nodeTypedValue = chunk;
        hasher.updateHex(String(node.text).replace(/\s+/g, ""));
      }
    } finally {
      try { stream.Close(); } catch (e) {}
    }
    return hasher.digestHex();
  }

  function computeFileSHA256(shell, fso, tempDir, exePath) {
    var digest = sha256Certutil(shell, fso, tempDir, exePath);
    if (digest) { return digest; }
    return sha256Fallback(exePath);
  }

  function isDeviceBusy(req) {
    return req && req.Status === 409 && String(req.ResponseText || "").indexOf("SCRIPT_DEVICE_BUSY") >= 0;
  }

  function exchangeAndLaunch(boot, busyAttempt, netAttempt) {
    var shell = new ActiveXObject("WScript.Shell");
    var fso = new ActiveXObject("Scripting.FileSystemObject");
    var procEnv = shell.Environment("PROCESS");
    var exePath = "";
    var keepExe = false;
    var retrying = false;
    try {
      var exHeaders = { "Content-Length": "0", "X-Script-Token": boot.token, "Accept": "application/json" };
      exHeaders[FORMAT_HEADER] = FORMAT_HTA;
      var exReq;
      try {
        exReq = httpSend("POST", boot.exchangeUrl, exHeaders, 15000);
      } catch (netErr) {
        if (netAttempt < 1) {
          retrying = true;
          window.setTimeout(function () { exchangeAndLaunch(boot, busyAttempt, netAttempt + 1); }, 1200);
          return;
        }
        throw netErr;
      }
      if (isDeviceBusy(exReq) && busyAttempt < 3) {
        retrying = true;
        window.setTimeout(function () { exchangeAndLaunch(boot, busyAttempt + 1, netAttempt); }, 1200);
        return;
      }
      if (exReq.Status >= 500 && netAttempt < 1) {
        retrying = true;
        window.setTimeout(function () { exchangeAndLaunch(boot, busyAttempt, netAttempt + 1); }, 1200);
        return;
      }
      if (exReq.Status !== 200) {
        throw new Error(extractErrorMessage(exReq.ResponseText, "\u811a\u672c\u5151\u6362\u5931\u8d25 (" + exReq.Status + ")"));
      }
      var manifest = parseJSON(exReq.ResponseText);
      if (!manifest || typeof manifest.downloadUrl !== "string" || typeof manifest.activationToken !== "string" ||
          typeof manifest.sha256 !== "string" || typeof manifest.bootstrapB64 !== "string" ||
          !/^https?:\/\//i.test(manifest.downloadUrl) || !/^[0-9a-f]{64}$/i.test(manifest.sha256)) {
        throw new Error("\u811a\u672c\u6e05\u5355\u6821\u9a8c\u5931\u8d25");
      }

      var dlHeaders = { "X-Script-Activation": manifest.activationToken };
      dlHeaders[FORMAT_HEADER] = FORMAT_HTA;
      var dlReq = httpSend("GET", manifest.downloadUrl, dlHeaders, 120000);
      if (dlReq.Status !== 200) {
        throw new Error(extractErrorMessage(dlReq.ResponseText, "\u5ba2\u6237\u7aef\u4e0b\u8f7d\u5931\u8d25 (" + dlReq.Status + ")"));
      }
      try {
        var cl = parseInt(dlReq.GetResponseHeader("Content-Length"), 10);
        if (!isNaN(cl) && cl > MAX_EXE_BYTES) {
          throw new Error("\u5ba2\u6237\u7aef\u4f53\u79ef\u8d85\u51fa 64 MiB \u4e0a\u9650");
        }
      } catch (clErr) {
        if (clErr && clErr.message && clErr.message.indexOf("64 MiB") >= 0) { throw clErr; }
      }

      var tempDir = String(fso.GetSpecialFolder(2));
      exePath = tempDir + "\\tikuhelper-" + randomHex32() + ".exe";
      if (exePath.indexOf('"') >= 0 || fso.FileExists(exePath)) {
        throw new Error("\u65e0\u6cd5\u521b\u5efa\u4e34\u65f6\u53ef\u6267\u884c\u6587\u4ef6");
      }
      var stream = new ActiveXObject("ADODB.Stream");
      stream.Type = 1;
      stream.Open();
      try {
        stream.Write(dlReq.ResponseBody);
        if (stream.Size <= 0 || stream.Size > MAX_EXE_BYTES) {
          throw new Error("\u5ba2\u6237\u7aef\u4f53\u79ef\u8d85\u51fa\u9650\u5236");
        }
        stream.SaveToFile(exePath, 1);
      } finally {
        try { stream.Close(); } catch (e) {}
      }

      var actual = computeFileSHA256(shell, fso, tempDir, exePath);
      if (actual.toLowerCase() !== manifest.sha256.toLowerCase()) {
        throw new Error("EXE SHA256 \u6821\u9a8c\u4e0d\u4e00\u81f4");
      }

      procEnv("CXPLUS_SCRIPT_BOOTSTRAP_B64") = manifest.bootstrapB64;
      if (manifest.managed) {
        if (manifest.debugMode) {
          shell.Run('cmd.exe /c ""' + exePath + '" --staged-boot --console & echo. & pause"', 1, true);
        } else {
          shell.Run('"' + exePath + '" --staged-boot', 0, false);
          keepExe = true;
        }
      } else {
        shell.Run('"' + exePath + '"', 1, true);
      }
    } catch (err) {
      var msg = (err && err.message) ? String(err.message) : "\u811a\u672c\u542f\u52a8\u5931\u8d25";
      try { shell.Popup(msg, 0, "TiKuHelper", 16); } catch (e) {}
    } finally {
      try { procEnv.Remove("CXPLUS_SCRIPT_BOOTSTRAP_B64"); } catch (e) {}
      if (!keepExe && exePath) {
        try { if (fso.FileExists(exePath)) { fso.DeleteFile(exePath, true); } } catch (e) {}
      }
      if (!retrying) {
        try { window.close(); } catch (e) {}
      }
    }
  }

  function run(attempt) {
    attempt = attempt || 0;
    var shell = new ActiveXObject("WScript.Shell");
    var retrying = false;
    try {
      var startHeaders = { "Content-Length": "0", "Accept": "application/json" };
      startHeaders[START_HEADER] = START_VALUE;
      startHeaders[FORMAT_HEADER] = FORMAT_HTA;
      var startReq = httpSend("POST", START_URL, startHeaders, 15000);
      if (isDeviceBusy(startReq) && attempt < 3) {
        retrying = true;
        window.setTimeout(function () { run(attempt + 1); }, 1200);
        return;
      }
      if (startReq.Status !== 200) {
        throw new Error(extractErrorMessage(startReq.ResponseText, "\u811a\u672c\u542f\u52a8\u88ab\u62d2\u7edd (" + startReq.Status + ")"));
      }
      var boot = parseJSON(startReq.ResponseText);
      if (!boot || typeof boot.exchangeUrl !== "string" || typeof boot.token !== "string" || !/^https?:\/\//i.test(boot.exchangeUrl) || boot.token.length === 0) {
        throw new Error("\u542f\u52a8\u51ed\u636e\u683c\u5f0f\u65e0\u6548");
      }
      retrying = true;
      exchangeAndLaunch(boot, 0, 0);
    } catch (err) {
      var msg = (err && err.message) ? String(err.message) : "\u811a\u672c\u542f\u52a8\u5931\u8d25";
      try { shell.Popup(msg, 0, "TiKuHelper", 16); } catch (e) {}
    } finally {
      if (!retrying) {
        try { window.close(); } catch (e) {}
      }
    }
  }

  window.onload = function () { run(0); };
})();
</script>
</head>
<body></body>
</html>`
}
