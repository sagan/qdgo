package qdimport

import "strings"

var helperDeps = map[string][]string{
	"_qdTest":          {"_qdIn", "_qdRegexMatch"},
	"_qdSelect":        {"_qdTest"},
	"_qdSelectAttr":    {"_qdTest"},
	"_qdApiUnicode":    {"_qdUnicode", "_qdJsonDumps"},
	"_qdApiUrldecode":  {"_qdUrldecode", "_qdJsonDumps"},
	"_qdToUuid":        {"_qdHash"},
	"_qdB2aBase64":     {"_qdB64Encode"},
	"_qdA2bBase64":     {"_qdB64Decode"},
	"_qdApiTimestamp":  {"_qdTimestamp", "_qdDateTime", "_qdJsonDumps"},
	"_qdApiRegex":      {"_qdRegexMatch", "_qdJsonDumps"},
	"_qdApiStrReplace": {"_qdRegexReplace", "_qdJsonDumps"},
}

var helperOrder = []string{
	"_qdIn",
	"_qdDefault",
	"_qdInt",
	"_qdFloat",
	"_qdBool",
	"_qdIsNum",
	"_qdAdd",
	"_qdSub",
	"_qdMultiply",
	"_qdDivide",
	"_qdRound",
	"_qdRange",
	"_qdSlice",
	"_qdUnicode",
	"_qdQuoteChinese",
	"_qdUrlencode",
	"_qdUrldecode",
	"_qdB64Encode",
	"_qdB64Decode",
	"_qdB2aBase64",
	"_qdA2bBase64",
	"_qdB2aHex",
	"_qdA2bHex",
	"_qdCrc32",
	"_qdFormat",
	"_qdMd5",
	"_qdHash",
	"_qdToUuid",
	"_qdAesEncrypt",
	"_qdAesDecrypt",
	"_qdTimestamp",
	"_qdDateTime",
	"_qdRegexMatch",
	"_qdRegexExtract",
	"_qdRegexReplace",
	"_qdRegexFindall",
	"_qdRegexSearch",
	"_qdTest",
	"_qdSelect",
	"_qdSelectAttr",
	"_qdStrReplace",
	"_qdIndent",
	"_qdTruncate",
	"_qdWordwrap",
	"_qdRandom",
	"_qdShuffle",
	"_qdJsonDumps",
	"_qdApiUnicode",
	"_qdApiUrldecode",
	"_qdApiRegex",
	"_qdApiStrReplace",
	"_qdApiTimestamp",
	"_qdApiNotepad",
	"_qdApiOcr",
}

var helperCode = map[string]string{
	"_qdIn": `function _qdIn(item, container) {
  if (container == null) return false;
  if (typeof container === "string") return container.includes(String(item));
  if (Array.isArray(container)) return container.includes(item);
  if (typeof container === "object") return Object.prototype.hasOwnProperty.call(container, item);
  return false;
}`,

	"_qdDefault": `function _qdDefault(val, defVal = "", booleanFlag = false) {
  if (booleanFlag) return val ? val : defVal;
  return (val === undefined || val === null || val === "") ? defVal : val;
}`,

	"_qdInt": `function _qdInt(val, defVal = 0, base = 10) {
  const n = parseInt(String(val), base);
  return Number.isNaN(n) ? defVal : n;
}`,

	"_qdFloat": `function _qdFloat(val, defVal = 0) {
  const n = parseFloat(String(val));
  return Number.isNaN(n) ? defVal : n;
}`,

	"_qdBool": `function _qdBool(val) {
  if (typeof val === "boolean") return val;
  if (typeof val === "number") return val === 1;
  const s = String(val ?? "").trim().toLowerCase();
  return s === "yes" || s === "on" || s === "1" || s === "true";
}`,

	"_qdIsNum": `function _qdIsNum(val) {
  if (typeof val === "number") return Number.isFinite(val);
  return /^-?\d+(\.\d+)?$/.test(String(val ?? "").trim());
}`,

	"_qdAdd": `function _qdAdd(...args) {
  return args.reduce((acc, v) => acc + (parseFloat(v) || 0), 0);
}`,

	"_qdSub": `function _qdSub(...args) {
  if (args.length === 0) return 0;
  return args.slice(1).reduce((acc, v) => acc - (parseFloat(v) || 0), parseFloat(args[0]) || 0);
}`,

	"_qdMultiply": `function _qdMultiply(...args) {
  if (args.length === 0) return 0;
  return args.slice(1).reduce((acc, v) => acc * (parseFloat(v) || 0), parseFloat(args[0]) || 0);
}`,

	"_qdDivide": `function _qdDivide(...args) {
  if (args.length === 0) return 0;
  return args.slice(1).reduce((acc, v) => acc / (parseFloat(v) || 1), parseFloat(args[0]) || 0);
}`,

	"_qdRound": `function _qdRound(val, precision = 0, method = "common") {
  const factor = Math.pow(10, precision);
  const n = Number(val) * factor;
  if (method === "ceil") return Math.ceil(n) / factor;
  if (method === "floor") return Math.floor(n) / factor;
  return Math.round(n) / factor;
}`,

	"_qdRange": `function _qdRange(start, stop, step = 1) {
  if (stop === undefined) { stop = start; start = 0; }
  const out = [];
  if (step > 0) { for (let i = start; i < stop; i += step) out.push(i); }
  else if (step < 0) { for (let i = start; i > stop; i += step) out.push(i); }
  return out;
}`,

	"_qdSlice": `function _qdSlice(val, start = null, stop = null, step = null) {
  if (val == null) return "";
  const isArr = Array.isArray(val);
  const seq = isArr ? val : String(val);
  const len = seq.length;
  if (step === null || step === undefined || step === 1) {
    const s = (start === null || start === undefined) ? 0 : start;
    return (stop === null || stop === undefined) ? seq.slice(s) : seq.slice(s, stop);
  }
  const st = Number(step);
  if (!st) throw new Error("slice step cannot be zero");
  let i, end;
  if (st > 0) {
    i = (start === null || start === undefined) ? 0 : (start < 0 ? Math.max(0, len + start) : Math.min(len, start));
    end = (stop === null || stop === undefined) ? len : (stop < 0 ? Math.max(0, len + stop) : Math.min(len, stop));
  } else {
    i = (start === null || start === undefined) ? len - 1 : (start < 0 ? Math.max(-1, len + start) : Math.min(len - 1, start));
    end = (stop === null || stop === undefined) ? -1 : (stop < 0 ? Math.max(-1, len + stop) : Math.min(len - 1, stop));
  }
  const out = [];
  if (st > 0) {
    for (; i < end; i += st) out.push(seq[i]);
  } else {
    for (; i > end; i += st) out.push(seq[i]);
  }
  return isArr ? out : out.join("");
}`,

	"_qdUnicode": `function _qdUnicode(val, htmlUnescape = false) {
  let s = val instanceof Uint8Array ? new TextDecoder().decode(val) : String(val ?? "");
  s = s.replace(/\\u([0-9a-fA-F]{4})/g, (_, h) => String.fromCharCode(parseInt(h, 16)));
  if (htmlUnescape) {
    const map = { "&amp;": "&", "&lt;": "<", "&gt;": ">", "&quot;": "\"", "&#39;": "'", "&apos;": "'", "&nbsp;": " " };
    s = s.replace(/&(amp|lt|gt|quot|#39|apos|nbsp);/g, (m) => map[m] || m);
    s = s.replace(/&#(\d+);/g, (_, d) => String.fromCodePoint(parseInt(d, 10)));
    s = s.replace(/&#x([0-9a-fA-F]+);/g, (_, h) => String.fromCodePoint(parseInt(h, 16)));
  }
  return s;
}`,

	"_qdQuoteChinese": `function _qdQuoteChinese(val, sep = "") {
  const s = String(val ?? "");
  let out = "";
  for (const ch of s) {
    if (ch.codePointAt(0) >= 128) {
      const enc = encodeURIComponent(ch);
      out += sep ? enc.replace(/%/g, sep + "%") : enc;
    } else {
      out += ch;
    }
  }
  return out;
}`,

	"_qdUrlencode": `function _qdUrlencode(val, forQs = false) {
  let s = encodeURIComponent(String(val ?? ""));
  if (forQs) {
    return s.replace(/%20/g, "+");
  }
  return s.replace(/%2F/gi, "/");
}`,

	"_qdUrldecode": `function _qdUrldecode(val, unquotePlus = false) {
  const raw = String(val ?? "");
  const prepared = unquotePlus ? raw.replace(/\+/g, " ") : raw;
  try { return decodeURIComponent(prepared); } catch (_) { return prepared; }
}`,

	"_qdB64Encode": `function _qdB64Encode(val) {
  const bytes = val instanceof Uint8Array ? val : new TextEncoder().encode(String(val ?? ""));
  const alpha = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
  let res = "";
  for (let i = 0; i < bytes.length; i += 3) {
    const b0 = bytes[i], b1 = i + 1 < bytes.length ? bytes[i + 1] : 0, b2 = i + 2 < bytes.length ? bytes[i + 2] : 0;
    res += alpha[b0 >> 2] + alpha[((b0 & 3) << 4) | (b1 >> 4)];
    res += i + 1 < bytes.length ? alpha[((b1 & 15) << 2) | (b2 >> 6)] : "=";
    res += i + 2 < bytes.length ? alpha[b2 & 63] : "=";
  }
  return res;
}`,

	"_qdB64Decode": `function _qdB64Decode(val) {
  const clean = String(val ?? "").replace(/[\s=]+/g, "");
  const alpha = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
  const bytes = new Uint8Array(Math.floor(clean.length * 3 / 4));
  let p = 0;
  for (let i = 0; i < clean.length; i += 4) {
    const c0 = alpha.indexOf(clean[i]), c1 = alpha.indexOf(clean[i + 1]);
    const c2 = i + 2 < clean.length ? alpha.indexOf(clean[i + 2]) : 0;
    const c3 = i + 3 < clean.length ? alpha.indexOf(clean[i + 3]) : 0;
    bytes[p++] = (c0 << 2) | (c1 >> 4);
    if (i + 2 < clean.length) bytes[p++] = ((c1 & 15) << 4) | (c2 >> 2);
    if (i + 3 < clean.length) bytes[p++] = ((c2 & 3) << 6) | c3;
  }
  return new TextDecoder().decode(bytes.subarray(0, p));
}`,

	"_qdB2aBase64": `function _qdB2aBase64(data, newline = true) {
  const out = _qdB64Encode(data);
  return newline ? out + "\n" : out;
}`,

	"_qdA2bBase64": `function _qdA2bBase64(data) {
  return _qdB64Decode(data);
}`,

	"_qdB2aHex": `function _qdB2aHex(data, sep = "", bytesPerSep = 1) {
  const bytes = data instanceof Uint8Array ? data : new TextEncoder().encode(String(data ?? ""));
  const hexes = [];
  for (let i = 0; i < bytes.length; i++) hexes.push(bytes[i].toString(16).padStart(2, "0"));
  if (!sep) return hexes.join("");
  const out = [];
  for (let i = 0; i < hexes.length; i += Math.max(1, bytesPerSep)) {
    out.push(hexes.slice(i, i + Math.max(1, bytesPerSep)).join(""));
  }
  return out.join(sep);
}`,

	"_qdA2bHex": `function _qdA2bHex(hexstr) {
  const clean = String(hexstr ?? "").replace(/\s+/g, "");
  const bytes = new Uint8Array(Math.floor(clean.length / 2));
  for (let i = 0; i < bytes.length; i++) bytes[i] = parseInt(clean.slice(i * 2, i * 2 + 2), 16);
  return new TextDecoder().decode(bytes);
}`,

	"_qdCrc32": `function _qdCrc32(data, init = 0) {
  const bytes = data instanceof Uint8Array ? data : new TextEncoder().encode(String(data ?? ""));
  let crc = (init ^ 0xffffffff) >>> 0;
  for (let i = 0; i < bytes.length; i++) {
    crc ^= bytes[i];
    for (let j = 0; j < 8; j++) {
      crc = (crc >>> 1) ^ (crc & 1 ? 0xedb88320 : 0);
    }
  }
  return (crc ^ 0xffffffff) >>> 0;
}`,

	"_qdFormat": `function _qdFormat(val, spec = "") {
  const m = String(spec).match(/\.(\d+)f$/);
  if (m) return Number(val).toFixed(parseInt(m[1], 10));
  return String(val ?? "");
}`,

	"_qdMd5": `function _qdMd5(val) {
  const bytes = val instanceof Uint8Array ? val : new TextEncoder().encode(String(val ?? ""));
  const k = [
    0xd76aa478,0xe8c7b756,0x242070db,0xc1bdceee,0xf57c0faf,0x4787c62a,0xa8304613,0xfd469501,
    0x698098d8,0x8b44f7af,0xffff5bb1,0x895cd7be,0x6b901122,0xfd987193,0xa679438e,0x49b40821,
    0xf61e2562,0xc040b340,0x265e5a51,0xe9b6c7aa,0xd62f105d,0x02441453,0xd8a1e681,0xe7d3fbc8,
    0x21e1cde6,0xc33707d6,0xf4d50d87,0x455a14ed,0xa9e3e905,0xfcefa3f8,0x676f02d9,0x8d2a4c8a,
    0xfffa3942,0x8771f681,0x6d9d6122,0xfde5380c,0xa4beea44,0x4bdecfa9,0xf6bb4b60,0xbebfbc70,
    0x289b7ec6,0xeaa127fa,0xd4ef3085,0x04881d05,0xd9d4d039,0xe6db99e5,0x1fa27cf8,0xc4ac5665,
    0xf4292244,0x432aff97,0xab9423a7,0xfc93a039,0x655b59c3,0x8f0ccc92,0xffeff47d,0x85845dd1,
    0x6fa87e4f,0xfe2ce6e0,0xa3014314,0x4e0811a1,0xf7537e82,0xbd3af235,0x2ad7d2bb,0xeb86d391
  ];
  const s = [
    7,12,17,22,7,12,17,22,7,12,17,22,7,12,17,22,
    5,9,14,20,5,9,14,20,5,9,14,20,5,9,14,20,
    4,11,16,23,4,11,16,23,4,11,16,23,4,11,16,23,
    6,10,15,21,6,10,15,21,6,10,15,21,6,10,15,21
  ];
  const bitLen = bytes.length * 8;
  const paddedLen = (((bytes.length + 8) >> 6) + 1) << 6;
  const buf = new Uint8Array(paddedLen);
  buf.set(bytes);
  buf[bytes.length] = 0x80;
  const dv = new DataView(buf.buffer);
  dv.setUint32(paddedLen - 8, bitLen >>> 0, true);
  dv.setUint32(paddedLen - 4, Math.floor(bitLen / 0x100000000), true);
  let a0 = 0x67452301, b0 = 0xefcdab89, c0 = 0x98badcfe, d0 = 0x10325476;
  for (let i = 0; i < paddedLen; i += 64) {
    let a = a0, b = b0, c = c0, d = d0;
    for (let j = 0; j < 64; j++) {
      let f, g;
      if (j < 16) { f = (b & c) | (~b & d); g = j; }
      else if (j < 32) { f = (d & b) | (~d & c); g = (5 * j + 1) % 16; }
      else if (j < 48) { f = b ^ c ^ d; g = (3 * j + 5) % 16; }
      else { f = c ^ (b | ~d); g = (7 * j) % 16; }
      const temp = d;
      d = c; c = b;
      const x = (a + f + k[j] + dv.getUint32(i + g * 4, true)) >>> 0;
      b = (b + ((x << s[j]) | (x >>> (32 - s[j])))) >>> 0;
      a = temp;
    }
    a0 = (a0 + a) >>> 0; b0 = (b0 + b) >>> 0; c0 = (c0 + c) >>> 0; d0 = (d0 + d) >>> 0;
  }
  const res = new Uint8Array(16);
  const rdv = new DataView(res.buffer);
  rdv.setUint32(0, a0, true); rdv.setUint32(4, b0, true); rdv.setUint32(8, c0, true); rdv.setUint32(12, d0, true);
  return Array.from(res).map(b => b.toString(16).padStart(2, "0")).join("");
}`,

	"_qdHash": `async function _qdHash(val, hashtype = "sha1") {
  const algMap = { sha1: "SHA-1", sha256: "SHA-256", sha384: "SHA-384", sha512: "SHA-512" };
  const alg = algMap[String(hashtype).toLowerCase()] || "SHA-1";
  const bytes = val instanceof Uint8Array ? val : new TextEncoder().encode(String(val ?? ""));
  const digest = await crypto.subtle.digest(alg, bytes);
  return Array.from(new Uint8Array(digest)).map(b => b.toString(16).padStart(2, "0")).join("");
}`,

	"_qdToUuid": `async function _qdToUuid(val, ns = "6ba7b811-9dad-11d1-80b4-00c04fd430c8") {
  const hex = ns.replace(/-/g, "");
  const nsBytes = new Uint8Array(16);
  for (let i = 0; i < 16; i++) nsBytes[i] = parseInt(hex.slice(i * 2, i * 2 + 2), 16);
  const valBytes = new TextEncoder().encode(String(val ?? ""));
  const input = new Uint8Array(16 + valBytes.length);
  input.set(nsBytes, 0);
  input.set(valBytes, 16);
  const digest = new Uint8Array(await crypto.subtle.digest("SHA-1", input)).slice(0, 16);
  digest[6] = (digest[6] & 0x0f) | 0x50;
  digest[8] = (digest[8] & 0x3f) | 0x80;
  const h = Array.from(digest).map(b => b.toString(16).padStart(2, "0")).join("");
  return h.slice(0,8) + "-" + h.slice(8,12) + "-" + h.slice(12,16) + "-" + h.slice(16,20) + "-" + h.slice(20);
}`,

	"_qdAesEncrypt": `async function _qdAesEncrypt(word, key, mode = "CBC", iv = "", outputFormat = "base64") {
  const enc = new TextEncoder();
  const keyBytes = enc.encode(String(key));
  const plainBytes = enc.encode(String(word));
  const upperMode = String(mode || "CBC").toUpperCase();
  let out;
  if (upperMode === "ECB") {
    const zeroIv = new Uint8Array(16);
    const cryptoKey = await crypto.subtle.importKey("raw", keyBytes, { name: "AES-CBC" }, false, ["encrypt"]);
    const padLen = 16 - (plainBytes.length % 16);
    const padded = new Uint8Array(plainBytes.length + padLen);
    padded.set(plainBytes);
    padded.fill(padLen, plainBytes.length);
    out = new Uint8Array(padded.length);
    for (let i = 0; i < padded.length; i += 16) {
      const blk = padded.subarray(i, i + 16);
      const encBlk = new Uint8Array(await crypto.subtle.encrypt({ name: "AES-CBC", iv: zeroIv }, cryptoKey, blk));
      out.set(encBlk.subarray(0, 16), i);
    }
  } else {
    const ivBytes = new Uint8Array(16);
    ivBytes.set(enc.encode(String(iv)).slice(0, 16));
    const algName = "AES-" + upperMode;
    const cryptoKey = await crypto.subtle.importKey("raw", keyBytes, { name: algName }, false, ["encrypt"]);
    const cipherBuf = await crypto.subtle.encrypt({ name: algName, iv: ivBytes, counter: ivBytes, length: 64 }, cryptoKey, plainBytes);
    out = new Uint8Array(cipherBuf);
  }
  if (outputFormat === "hex") return Array.from(out).map(b => b.toString(16).padStart(2, "0")).join("");
  const alpha = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
  let res = "";
  for (let i = 0; i < out.length; i += 3) {
    const b0 = out[i], b1 = i + 1 < out.length ? out[i + 1] : 0, b2 = i + 2 < out.length ? out[i + 2] : 0;
    res += alpha[b0 >> 2] + alpha[((b0 & 3) << 4) | (b1 >> 4)];
    res += i + 1 < out.length ? alpha[((b1 & 15) << 2) | (b2 >> 6)] : "=";
    res += i + 2 < out.length ? alpha[b2 & 63] : "=";
  }
  return res;
}`,

	"_qdAesDecrypt": `async function _qdAesDecrypt(word, key, mode = "CBC", iv = "", inputFormat = "base64") {
  const enc = new TextEncoder();
  const keyBytes = enc.encode(String(key));
  let data;
  if (inputFormat === "hex") {
    const clean = String(word).replace(/\s+/g, "");
    data = new Uint8Array(clean.length / 2);
    for (let i = 0; i < data.length; i++) data[i] = parseInt(clean.slice(i * 2, i * 2 + 2), 16);
  } else {
    const clean = String(word).replace(/[\s=]+/g, "");
    const alpha = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
    const out = new Uint8Array(Math.floor(clean.length * 3 / 4));
    let p = 0;
    for (let i = 0; i < clean.length; i += 4) {
      const c0 = alpha.indexOf(clean[i]), c1 = alpha.indexOf(clean[i + 1]);
      const c2 = i + 2 < clean.length ? alpha.indexOf(clean[i + 2]) : 0;
      const c3 = i + 3 < clean.length ? alpha.indexOf(clean[i + 3]) : 0;
      out[p++] = (c0 << 2) | (c1 >> 4);
      if (i + 2 < clean.length) out[p++] = ((c1 & 15) << 4) | (c2 >> 2);
      if (i + 3 < clean.length) out[p++] = ((c2 & 3) << 6) | c3;
    }
    data = out.subarray(0, p);
  }
  const upperMode = String(mode || "CBC").toUpperCase();
  if (upperMode === "ECB") {
    const zeroIv = new Uint8Array(16);
    const encKey = await crypto.subtle.importKey("raw", keyBytes, { name: "AES-CBC" }, false, ["encrypt"]);
    const decKey = await crypto.subtle.importKey("raw", keyBytes, { name: "AES-CBC" }, false, ["decrypt"]);
    const plain = new Uint8Array(data.length);
    for (let i = 0; i < data.length; i += 16) {
      const c = data.subarray(i, i + 16);
      const tweak = new Uint8Array(16);
      for (let j = 0; j < 16; j++) tweak[j] = c[j] ^ 16;
      const x = new Uint8Array(await crypto.subtle.encrypt({ name: "AES-CBC", iv: zeroIv }, encKey, tweak)).subarray(0, 16);
      const combined = new Uint8Array(32);
      combined.set(c, 0);
      combined.set(x, 16);
      const decBlk = new Uint8Array(await crypto.subtle.decrypt({ name: "AES-CBC", iv: zeroIv }, decKey, combined));
      plain.set(decBlk.subarray(0, 16), i);
    }
    const padLen = plain.length > 0 ? plain[plain.length - 1] : 0;
    const unpadded = (padLen >= 1 && padLen <= 16) ? plain.subarray(0, plain.length - padLen) : plain;
    return new TextDecoder().decode(unpadded);
  }
  const ivBytes = new Uint8Array(16);
  ivBytes.set(enc.encode(String(iv)).slice(0, 16));
  const algName = "AES-" + upperMode;
  const cryptoKey = await crypto.subtle.importKey("raw", keyBytes, { name: algName }, false, ["decrypt"]);
  const plainBuf = await crypto.subtle.decrypt({ name: algName, iv: ivBytes, counter: ivBytes, length: 64 }, cryptoKey, data);
  return new TextDecoder().decode(new Uint8Array(plainBuf));
}`,

	"_qdTimestamp": `function _qdTimestamp(type = "int") {
  return type === "float" ? Date.now() / 1000 : Math.floor(Date.now() / 1000);
}`,

	"_qdDateTime": `function _qdDateTime(showDate = 1, showTime = 1, diffHours = 0) {
  const d = new Date(Date.now() + Number(diffHours) * 3600000);
  const pad = (n) => String(n).padStart(2, "0");
  const datePart = d.getFullYear() + "-" + pad(d.getMonth() + 1) + "-" + pad(d.getDate());
  const timePart = pad(d.getHours()) + ":" + pad(d.getMinutes()) + ":" + pad(d.getSeconds());
  if (showDate && showTime) return datePart + " " + timePart;
  if (showDate) return datePart;
  if (showTime) return timePart;
  return "";
}`,

	"_qdRegexMatch": `function _qdRegexMatch(pattern, target) {
  let pat = String(pattern);
  let flags = "";
  const slash = pat.match(/^\/([\s\S]+)\/([gimsuy]+)$/);
  if (slash) {
    pat = slash[1];
    flags = slash[2].replace(/g/g, "");
  }
  const m = pat.match(/^\(\?([ims]+)\)/);
  if (m) {
    for (const f of m[1]) {
      if (!flags.includes(f)) flags += f;
    }
    pat = pat.slice(m[0].length);
  }
  return new RegExp(pat, flags).exec(String(target ?? ""));
}`,

	"_qdRegexExtract": `function _qdRegexExtract(pattern, target) {
  let pat = String(pattern);
  let flags = "";
  let global = false;
  const slash = pat.match(/^\/([\s\S]+)\/([gimsuy]+)$/);
  if (slash) {
    pat = slash[1];
    for (const f of slash[2]) {
      if (f === "g") global = true;
      else if (!flags.includes(f)) flags += f;
    }
  }
  const m = pat.match(/^\(\?([ims]+)\)/);
  if (m) {
    for (const f of m[1]) {
      if (!flags.includes(f)) flags += f;
    }
    pat = pat.slice(m[0].length);
  }
  const str = String(target ?? "");
  if (global) {
    const re = new RegExp(pat, flags + "g");
    const out = [];
    let hit;
    while ((hit = re.exec(str)) !== null) {
      if (hit.length === 1) out.push(hit[0]);
      else if (hit.length === 2) out.push(hit[1] ?? "");
      else out.push(hit.slice(1).map(v => v ?? ""));
      if (hit.index === re.lastIndex) re.lastIndex++;
    }
    return out;
  }
  const hit = new RegExp(pat, flags).exec(str);
  return hit ? (hit[1] ?? hit[0]) : undefined;
}`,

	"_qdRegexReplace": `function _qdRegexReplace(val, pattern, repl, count = 0, ignorecase = false, multiline = false) {
  let flags = (ignorecase ? "i" : "") + (multiline ? "m" : "");
  if (!count || count <= 0) flags += "g";
  let s = String(val ?? "");
  const re = new RegExp(pattern, flags);
  if (count && count > 0) {
    for (let i = 0; i < count; i++) s = s.replace(re, repl);
    return s;
  }
  return s.replace(re, repl);
}`,

	"_qdRegexFindall": `function _qdRegexFindall(val, pattern, ignorecase = false, multiline = false) {
  const flags = "g" + (ignorecase ? "i" : "") + (multiline ? "m" : "");
  const re = new RegExp(pattern, flags);
  const out = [];
  let m;
  while ((m = re.exec(String(val ?? ""))) !== null) {
    out.push(m.length > 1 ? m[1] : m[0]);
    if (m.index === re.lastIndex) re.lastIndex++;
  }
  return out;
}`,

	"_qdRegexSearch": `function _qdRegexSearch(val, pattern, groups = [], ignorecase = false, multiline = false) {
  const flags = (ignorecase ? "i" : "") + (multiline ? "m" : "");
  const m = new RegExp(pattern, flags).exec(String(val ?? ""));
  if (!m) return [];
  if (!groups || groups.length === 0) return [m[0]];
  return groups.map(g => {
    const idx = parseInt(String(g).replace(/\\D/g, ""), 10);
    return Number.isNaN(idx) ? "" : (m[idx] ?? "");
  });
}`,

	"_qdTest": `function _qdTest(val, testName, ...args) {
  if (!testName) return Boolean(val);
  switch (String(testName)) {
    case "equalto": case "eq": case "==": return val == args[0];
    case "ne": case "!=": return val != args[0];
    case "lt": case "lessthan": case "<": return val < args[0];
    case "le": case "<=": return val <= args[0];
    case "gt": case "greaterthan": case ">": return val > args[0];
    case "ge": case ">=": return val >= args[0];
    case "in": return _qdIn(val, args[0]);
    case "defined": return val !== undefined;
    case "undefined": return val === undefined;
    case "none": return val === null || val === undefined;
    case "true": return val === true;
    case "false": return val === false;
    case "boolean": return typeof val === "boolean";
    case "string": return typeof val === "string";
    case "number": return typeof val === "number";
    case "integer": return Number.isInteger(val);
    case "float": return typeof val === "number" && !Number.isInteger(val);
    case "mapping": return val !== null && typeof val === "object" && !Array.isArray(val);
    case "sequence": case "iterable": return Array.isArray(val) || typeof val === "string";
    case "even": return Number(val) % 2 === 0;
    case "odd": return Number(val) % 2 !== 0;
    case "divisibleby": return Number(args[0]) !== 0 && Number(val) % Number(args[0]) === 0;
    case "lower": return typeof val === "string" && val === val.toLowerCase() && val !== val.toUpperCase();
    case "upper": return typeof val === "string" && val === val.toUpperCase() && val !== val.toLowerCase();
    case "startswith": return String(val ?? "").startsWith(String(args[0] ?? ""));
    case "endswith": return String(val ?? "").endsWith(String(args[0] ?? ""));
    case "sameas": return val === args[0];
    case "search": return Boolean(_qdRegexMatch(args[0], val));
    case "match": return new RegExp("^(?:" + String(args[0] ?? "") + ")").test(String(val ?? ""));
    default: return Boolean(val);
  }
}`,

	"_qdSelect": `function _qdSelect(arr, testName = null, invert = false, ...args) {
  return Array.from(arr ?? []).filter(item => {
    const ok = _qdTest(item, testName, ...args);
    return invert ? !ok : ok;
  });
}`,

	"_qdSelectAttr": `function _qdSelectAttr(arr, attr, testName = null, invert = false, ...args) {
  return Array.from(arr ?? []).filter(item => {
    const ok = _qdTest(item?.[attr], testName, ...args);
    return invert ? !ok : ok;
  });
}`,

	"_qdStrReplace": `function _qdStrReplace(val, oldStr, newStr, count = null) {
  let s = String(val ?? "");
  if (count === null || count === undefined) return s.split(oldStr).join(newStr);
  for (let i = 0; i < count; i++) s = s.replace(oldStr, newStr);
  return s;
}`,

	"_qdIndent": `function _qdIndent(val, width = 4, first = false, blank = false) {
  const pad = " ".repeat(width);
  return String(val ?? "").split("\n").map((line, idx) => {
    if (idx === 0 && !first) return line;
    if (line === "" && !blank) return line;
    return pad + line;
  }).join("\n");
}`,

	"_qdTruncate": `function _qdTruncate(val, length = 255, killwords = false, end = "...") {
  const s = String(val ?? "");
  if (s.length <= length) return s;
  return s.slice(0, Math.max(0, length - end.length)) + end;
}`,

	"_qdWordwrap": `function _qdWordwrap(val, width = 79, breakLong = true, wrapStr = "\n") {
  const s = String(val ?? "");
  const re = new RegExp(".{1," + Math.max(1, width) + "}", "g");
  return (s.match(re) || [s]).join(wrapStr || "\n");
}`,

	"_qdRandom": `function _qdRandom(min = 0, max = 1, unit = 0) {
  const val = Math.random() * (max - min) + min;
  return unit > 0 ? Number(val.toFixed(unit)) : Math.floor(val);
}`,

	"_qdShuffle": `function _qdShuffle(arr) {
  const a = Array.from(arr ?? []);
  for (let i = a.length - 1; i > 0; i--) {
    const j = Math.floor(Math.random() * (i + 1));
    [a[i], a[j]] = [a[j], a[i]];
  }
  return a;
}`,

	"_qdJsonDumps": `function _qdJsonDumps(val) {
  if (Array.isArray(val)) return "[" + val.map(v => v === undefined ? "null" : _qdJsonDumps(v)).join(", ") + "]";
  if (val && typeof val === "object") {
    return "{" + Object.entries(val).filter(([, v]) => v !== undefined).map(([k, v]) => JSON.stringify(k) + ": " + _qdJsonDumps(v)).join(", ") + "}";
  }
  return JSON.stringify(val);
}`,

	"_qdApiUnicode": `function _qdApiUnicode(params) {
  const content = params.content ?? "";
  const htmlUnescape = String(params.html_unescape ?? "").toLowerCase() === "true";
  const result = _qdUnicode(content, htmlUnescape);
  return _qdJsonDumps({ "状态": "200", "转换后": result });
}`,

	"_qdApiUrldecode": `function _qdApiUrldecode(params) {
  const content = params.content ?? "";
  const unquotePlus = String(params.unquote_plus ?? "").toLowerCase() === "true";
  const result = _qdUrldecode(content, unquotePlus);
  return _qdJsonDumps({ "状态": "200", "转换后": result });
}`,

	"_qdApiRegex": `function _qdApiRegex(params) {
  const m = _qdRegexMatch(params.p ?? "", params.data ?? "");
  const out = { "状态": m ? "OK" : "FAIL" };
  if (m) {
    for (let i = 0; i < m.length; i++) out[String(i)] = m[i] ?? "";
  }
  return _qdJsonDumps(out);
}`,

	"_qdApiStrReplace": `function _qdApiStrReplace(params) {
  const res = _qdRegexReplace(params.s ?? "", params.p ?? "", params.t ?? "");
  if (params.r === "text") return res;
  return _qdJsonDumps({ "状态": "200", "转换后": res });
}`,

	"_qdApiTimestamp": `function _qdApiTimestamp(params) {
  const now = Date.now();
  return _qdJsonDumps({
    "时间戳": Math.floor(now / 1000),
    "时间": _qdDateTime(1, 1, 0),
    "10位时间戳": Math.floor(now / 1000),
    "13位时间戳": now,
    "16位时间戳": now * 1000
  });
}`,

	"_qdApiNotepad": `function _qdApiNotepad(params) {
  const id = String(params.id_notepad ?? "0").trim() || "0";
  const envKey = "NOTEPAD_" + id;
  const f = String(params.f ?? "read").toLowerCase();
  const cur = Object.prototype.hasOwnProperty.call(_qdUpdateEnv, envKey)
    ? _qdUpdateEnv[envKey]
    : String(process.env[envKey] ?? "");
  if (f.includes("write")) {
    _qdUpdateEnv[envKey] = String(params.data ?? "");
  } else if (f.includes("append")) {
    _qdUpdateEnv[envKey] = cur + "\r\n" + String(params.data ?? "");
  }
  return cur;
}`,

	"_qdApiOcr": `async function _qdApiOcr(params) {
  const input = (params && (params.img || params.imgurl)) || "";
  if (!input) return "";
  const resp = await fetch(process.env.OCR_URL, {
    method: "POST",
    body: String(input),
  });
  if (!resp.ok) {
    throw new Error("OCR failed: HTTP " + resp.status + " " + (await resp.text()));
  }
  return await resp.text();
}`,
}

func emitUsedHelpers(used map[string]bool) string {
	resolved := make(map[string]bool, len(used))
	var visit func(name string)
	visit = func(name string) {
		if resolved[name] {
			return
		}
		resolved[name] = true
		for _, dep := range helperDeps[name] {
			visit(dep)
		}
	}
	for k, v := range used {
		if v {
			visit(k)
		}
	}

	var parts []string
	for _, name := range helperOrder {
		if resolved[name] {
			if code, ok := helperCode[name]; ok {
				parts = append(parts, code)
			}
		}
	}
	return strings.Join(parts, "\n\n")
}
