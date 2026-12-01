package runner

import (
	"context"
	"testing"

	"github.com/sagan/qdgo/internal/store"
)

func runCryptoJSTest(t *testing.T, name, script string) {
	t.Helper()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	profiles, err := st.ListProfiles()
	if err != nil || len(profiles) == 0 {
		t.Fatalf("ListProfiles: %v", err)
	}
	task := store.Task{
		Name:      name,
		TaskType:  "js",
		ProfileID: profiles[0].ID,
		Script:    script,
	}
	if err := st.CreateTask(&task); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	r := NewRunner(st, nil)
	logEntry, err := r.RunTask(context.Background(), task.ID, "test")
	if err != nil {
		t.Fatalf("RunTask: %v", err)
	}
	if logEntry.Status != "success" {
		t.Fatalf("script %q failed: status=%q msg=%q", name, logEntry.Status, logEntry.Message)
	}
}

func TestJSWebCryptoCoreAndErrors(t *testing.T) {
	runCryptoJSTest(t, "core globals and getRandomValues/randomUUID", `
		function assert(cond, msg) {
			if (!cond) throw new Error("Assertion failed: " + msg);
		}

		// Constructors & instanceof
		assert(typeof crypto === "object" && crypto !== null, "crypto global");
		assert(crypto instanceof Crypto, "crypto instanceof Crypto");
		assert(crypto.subtle instanceof SubtleCrypto, "crypto.subtle instanceof SubtleCrypto");

		for (const Ctor of [Crypto, SubtleCrypto, CryptoKey]) {
			let threw = false;
			try { new Ctor(); } catch (e) { threw = e instanceof TypeError; }
			assert(threw, Ctor.name + " should throw TypeError on new");
		}

		// randomUUID
		const uuidRe = /^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$/;
		const u1 = crypto.randomUUID();
		const u2 = crypto.randomUUID();
		assert(uuidRe.test(u1), "uuid1 format: " + u1);
		assert(uuidRe.test(u2), "uuid2 format: " + u2);
		assert(u1 !== u2, "uuids must be unique");

		// getRandomValues on integer TypedArrays & subarrays
		const full = new Uint8Array(16);
		const sub = full.subarray(4, 12);
		const ret = crypto.getRandomValues(sub);
		assert(ret === sub, "getRandomValues must return same typed array");
		assert(full.slice(0, 4).every(b => b === 0), "prefix untouched");
		assert(full.slice(12).every(b => b === 0), "suffix untouched");
		assert(sub.some(b => b !== 0), "subarray filled");

		for (const T of [Int8Array, Uint8ClampedArray, Int16Array, Uint16Array, Int32Array, Uint32Array, BigInt64Array, BigUint64Array]) {
			const arr = new T(4);
			assert(crypto.getRandomValues(arr) === arr, T.name + " works");
		}
		assert(crypto.getRandomValues(new Uint8Array(0)).length === 0, "0-length works");
		assert(crypto.getRandomValues(new Uint8Array(65536)).length === 65536, "65536-byte works");

		// getRandomValues error cases
		for (const bad of [new Float32Array(4), new Float64Array(4), new DataView(new ArrayBuffer(8))]) {
			let err = null;
			try { crypto.getRandomValues(bad); } catch (e) { err = e; }
			assert(err instanceof DOMException && err.name === "TypeMismatchError", "TypeMismatchError for " + bad.constructor.name);
		}
		for (const bad of [new ArrayBuffer(8), {}, "str", 123, null, undefined]) {
			let err = null;
			try { crypto.getRandomValues(bad); } catch (e) { err = e; }
			assert(err instanceof TypeError, "TypeError for non-ArrayBufferView");
		}
		{
			let err = null;
			try { crypto.getRandomValues(new Uint8Array(65537)); } catch (e) { err = e; }
			assert(err instanceof DOMException && err.name === "QuotaExceededError", "QuotaExceededError > 65536");
		}
		return 0;
	`)
}

func TestJSWebCryptoDigestAndHMAC(t *testing.T) {
	runCryptoJSTest(t, "digest and HMAC", `
		function assert(cond, msg) {
			if (!cond) throw new Error("Assertion failed: " + msg);
		}
		function toHex(buf) {
			return Array.from(new Uint8Array(buf)).map(b => b.toString(16).padStart(2, "0")).join("");
		}
		function strBytes(s) {
			const arr = new Uint8Array(s.length);
			for (let i = 0; i < s.length; i++) arr[i] = s.charCodeAt(i);
			return arr;
		}

		// Known SHA vectors for "abc"
		const abc = strBytes("abc");
		assert(toHex(await crypto.subtle.digest("SHA-1", abc)) === "a9993e364706816aba3e25717850c26c9cd0d89d", "SHA-1");
		assert(toHex(await crypto.subtle.digest("sha-256", abc)) === "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad", "SHA-256");
		assert(toHex(await crypto.subtle.digest({ name: "SHA-384" }, abc)) === "cb00753f45a35e8bb5a03d699ac65007272c32ab0eded1631a8b605a43ff5bed8086072ba1e7cc2358baeca134c825a7", "SHA-384");
		assert(toHex(await crypto.subtle.digest("SHA-512", abc)) === "ddaf35a193617abacc417349ae20413112e6fa4e89a97ea20a9eeee64b55d39a2192992a274fc1a836ba3c23a3feebbd454d4423643ce80e2a9ac94fa54ca49f", "SHA-512");

		// Unsupported algorithm must reject Promise (not throw synchronously)
		const md5Promise = crypto.subtle.digest("MD5", abc);
		assert(md5Promise instanceof Promise, "digest returns Promise even on error");
		let md5Err = null;
		try { await md5Promise; } catch (e) { md5Err = e; }
		assert(md5Err instanceof DOMException && md5Err.name === "NotSupportedError", "MD5 -> NotSupportedError");

		// HMAC RFC 4231 Test Case 2 (key="Jefe", data="what do ya want for nothing?")
		const hmacKey = await crypto.subtle.importKey(
			"raw",
			strBytes("Jefe"),
			{ name: "HMAC", hash: "SHA-256" },
			true,
			["sign", "verify"]
		);
		assert(hmacKey instanceof CryptoKey, "hmacKey instanceof CryptoKey");
		assert(hmacKey.type === "secret" && hmacKey.extractable === true, "hmacKey metadata");
		assert(hmacKey.algorithm.name === "HMAC" && hmacKey.algorithm.hash.name === "SHA-256" && hmacKey.algorithm.length === 32, "hmacKey algorithm");

		const sig = await crypto.subtle.sign("HMAC", hmacKey, strBytes("what do ya want for nothing?"));
		assert(toHex(sig) === "5bdcc146bf60754e6a042426089575c75a003f089d2739839dec58b964ec3843", "RFC 4231 HMAC-SHA256");
		assert(await crypto.subtle.verify("HMAC", hmacKey, sig, strBytes("what do ya want for nothing?")) === true, "HMAC verify true");
		assert(await crypto.subtle.verify("HMAC", hmacKey, sig, strBytes("tampered")) === false, "HMAC verify false");

		// Export/Import JWK round-trip
		const jwk = await crypto.subtle.exportKey("jwk", hmacKey);
		assert(jwk.kty === "oct" && jwk.alg === "HS256", "HMAC JWK");
		const hmacKey2 = await crypto.subtle.importKey("jwk", jwk, { name: "HMAC", hash: "SHA-256" }, false, ["verify"]);
		assert(await crypto.subtle.verify("HMAC", hmacKey2, sig, strBytes("what do ya want for nothing?")) === true, "HMAC JWK verify");

		// Non-extractable exportKey rejects with InvalidAccessError
		let expErr = null;
		try { await crypto.subtle.exportKey("raw", hmacKey2); } catch (e) { expErr = e; }
		assert(expErr instanceof DOMException && expErr.name === "InvalidAccessError", "exportKey non-extractable");

		return 0;
	`)
}

func TestJSWebCryptoAESAndWrap(t *testing.T) {
	runCryptoJSTest(t, "AES-GCM, AES-CBC, AES-CTR, AES-KW", `
		function assert(cond, msg) {
			if (!cond) throw new Error("Assertion failed: " + msg);
		}
		function eq(a, b) {
			const ua = new Uint8Array(a), ub = new Uint8Array(b);
			if (ua.length !== ub.length) return false;
			for (let i = 0; i < ua.length; i++) if (ua[i] !== ub[i]) return false;
			return true;
		}
		const msg = new Uint8Array([1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17]);

		// AES-GCM
		const gcmKey = await crypto.subtle.generateKey({ name: "AES-GCM", length: 256 }, true, ["encrypt", "decrypt"]);
		const iv12 = crypto.getRandomValues(new Uint8Array(12));
		const aad = new Uint8Array([0xaa, 0xbb]);
		const ct = await crypto.subtle.encrypt({ name: "AES-GCM", iv: iv12, additionalData: aad, tagLength: 128 }, gcmKey, msg);
		const pt = await crypto.subtle.decrypt({ name: "AES-GCM", iv: iv12, additionalData: aad, tagLength: 128 }, gcmKey, ct);
		assert(eq(pt, msg), "AES-GCM round-trip");

		let gcmErr = null;
		try {
			await crypto.subtle.decrypt({ name: "AES-GCM", iv: iv12, additionalData: new Uint8Array([0xaa, 0xbc]) }, gcmKey, ct);
		} catch (e) { gcmErr = e; }
		assert(gcmErr instanceof DOMException && gcmErr.name === "OperationError", "AES-GCM AAD mismatch");

		// AES-CBC
		const cbcKey = await crypto.subtle.generateKey({ name: "AES-CBC", length: 128 }, true, ["encrypt", "decrypt"]);
		const iv16 = crypto.getRandomValues(new Uint8Array(16));
		const cbcCt = await crypto.subtle.encrypt({ name: "AES-CBC", iv: iv16 }, cbcKey, msg);
		assert(cbcCt.byteLength === 32, "AES-CBC PKCS7 padded length");
		const cbcPt = await crypto.subtle.decrypt({ name: "AES-CBC", iv: iv16 }, cbcKey, cbcCt);
		assert(eq(cbcPt, msg), "AES-CBC round-trip");

		// AES-CTR
		const ctrKey = await crypto.subtle.generateKey({ name: "AES-CTR", length: 192 }, true, ["encrypt", "decrypt"]);
		const counter = new Uint8Array(16);
		counter[15] = 0xff;
		const ctrCt = await crypto.subtle.encrypt({ name: "AES-CTR", counter, length: 64 }, ctrKey, msg);
		const ctrPt = await crypto.subtle.decrypt({ name: "AES-CTR", counter, length: 64 }, ctrKey, ctrCt);
		assert(eq(ctrPt, msg), "AES-CTR round-trip");

		// AES-KW wrapKey / unwrapKey
		const kwKey = await crypto.subtle.generateKey({ name: "AES-KW", length: 256 }, true, ["wrapKey", "unwrapKey"]);
		const wrapped = await crypto.subtle.wrapKey("raw", gcmKey, kwKey, "AES-KW");
		const unwrapped = await crypto.subtle.unwrapKey("raw", wrapped, kwKey, "AES-KW", "AES-GCM", true, ["encrypt", "decrypt"]);
		assert(eq(await crypto.subtle.exportKey("raw", gcmKey), await crypto.subtle.exportKey("raw", unwrapped)), "AES-KW wrap/unwrap raw");

		return 0;
	`)
}

func TestJSWebCryptoKDFAndAsymmetric(t *testing.T) {
	runCryptoJSTest(t, "PBKDF2, HKDF, ECDSA, ECDH, Ed25519, X25519, RSA", `
		function assert(cond, msg) {
			if (!cond) throw new Error("Assertion failed: " + msg);
		}
		function toHex(buf) {
			return Array.from(new Uint8Array(buf)).map(b => b.toString(16).padStart(2, "0")).join("");
		}
		function strBytes(s) {
			const arr = new Uint8Array(s.length);
			for (let i = 0; i < s.length; i++) arr[i] = s.charCodeAt(i);
			return arr;
		}

		// PBKDF2 RFC 6070 vector: password="password", salt="salt", c=1, dkLen=32 -> 120fb6cffcf8b32c43e7225256c4f837a86548c92ccc35480805987cb70be17b
		const pbkdf2Key = await crypto.subtle.importKey("raw", strBytes("password"), "PBKDF2", false, ["deriveBits", "deriveKey"]);
		const pbkdf2Bits = await crypto.subtle.deriveBits({ name: "PBKDF2", salt: strBytes("salt"), iterations: 1, hash: "SHA-256" }, pbkdf2Key, 256);
		assert(toHex(pbkdf2Bits) === "120fb6cffcf8b32c43e7225256c4f837a86548c92ccc35480805987cb70be17b", "PBKDF2 RFC vector");

		// HKDF deriveKey -> AES-GCM
		const hkdfKey = await crypto.subtle.importKey("raw", new Uint8Array(32).fill(0x0b), "HKDF", false, ["deriveKey"]);
		const derivedAES = await crypto.subtle.deriveKey(
			{ name: "HKDF", hash: "SHA-256", salt: new Uint8Array(16), info: strBytes("ctx") },
			hkdfKey,
			{ name: "AES-GCM", length: 256 },
			true,
			["encrypt", "decrypt"]
		);
		assert(derivedAES.algorithm.name === "AES-GCM" && derivedAES.algorithm.length === 256, "HKDF deriveKey");

		// ECDSA P-256 (IEEE P1363 64-byte signature) + JWK round-trip
		const ecPair = await crypto.subtle.generateKey({ name: "ECDSA", namedCurve: "P-256" }, true, ["sign", "verify"]);
		assert(ecPair.publicKey.type === "public" && ecPair.privateKey.type === "private", "ECDSA key types");
		const ecSig = await crypto.subtle.sign({ name: "ECDSA", hash: "SHA-256" }, ecPair.privateKey, strBytes("hello"));
		assert(ecSig.byteLength === 64, "ECDSA P-256 signature must be 64 bytes (IEEE P1363)");
		assert(await crypto.subtle.verify({ name: "ECDSA", hash: "SHA-256" }, ecPair.publicKey, ecSig, strBytes("hello")) === true, "ECDSA verify");
		const ecJwk = await crypto.subtle.exportKey("jwk", ecPair.publicKey);
		const ecPub2 = await crypto.subtle.importKey("jwk", ecJwk, { name: "ECDSA", namedCurve: "P-256" }, true, ["verify"]);
		assert(await crypto.subtle.verify({ name: "ECDSA", hash: "SHA-256" }, ecPub2, ecSig, strBytes("hello")) === true, "ECDSA JWK verify");

		// ECDH P-256
		const alice = await crypto.subtle.generateKey({ name: "ECDH", namedCurve: "P-256" }, false, ["deriveBits"]);
		const bob = await crypto.subtle.generateKey({ name: "ECDH", namedCurve: "P-256" }, false, ["deriveBits"]);
		assert(alice.publicKey.usages.length === 0, "ECDH publicKey usages empty");
		const s1 = await crypto.subtle.deriveBits({ name: "ECDH", public: bob.publicKey }, alice.privateKey, 256);
		const s2 = await crypto.subtle.deriveBits({ name: "ECDH", public: alice.publicKey }, bob.privateKey, 256);
		assert(toHex(s1) === toHex(s2) && s1.byteLength === 32, "ECDH shared secret");

		// Ed25519
		const edPair = await crypto.subtle.generateKey("Ed25519", true, ["sign", "verify"]);
		const edSig = await crypto.subtle.sign("Ed25519", edPair.privateKey, strBytes("ed25519 msg"));
		assert(edSig.byteLength === 64, "Ed25519 signature 64 bytes");
		assert(await crypto.subtle.verify("Ed25519", edPair.publicKey, edSig, strBytes("ed25519 msg")) === true, "Ed25519 verify");

		// X25519
		const x1 = await crypto.subtle.generateKey("X25519", false, ["deriveBits"]);
		const x2 = await crypto.subtle.generateKey("X25519", false, ["deriveBits"]);
		const xs1 = await crypto.subtle.deriveBits({ name: "X25519", public: x2.publicKey }, x1.privateKey, 256);
		const xs2 = await crypto.subtle.deriveBits({ name: "X25519", public: x1.publicKey }, x2.privateKey, 256);
		assert(toHex(xs1) === toHex(xs2) && xs1.byteLength === 32, "X25519 shared secret");

		// RSA-OAEP & RSA-PSS
		const rsaOaep = await crypto.subtle.generateKey(
			{ name: "RSA-OAEP", modulusLength: 2048, publicExponent: new Uint8Array([1, 0, 1]), hash: "SHA-256" },
			true,
			["encrypt", "decrypt"]
		);
		const rsaCt = await crypto.subtle.encrypt({ name: "RSA-OAEP", label: strBytes("lbl") }, rsaOaep.publicKey, strBytes("secret"));
		const rsaPt = await crypto.subtle.decrypt({ name: "RSA-OAEP", label: strBytes("lbl") }, rsaOaep.privateKey, rsaCt);
		assert(toHex(rsaPt) === toHex(strBytes("secret")), "RSA-OAEP round-trip");

		const rsaPss = await crypto.subtle.generateKey(
			{ name: "RSA-PSS", modulusLength: 2048, publicExponent: new Uint8Array([1, 0, 1]), hash: "SHA-256" },
			true,
			["sign", "verify"]
		);
		const pssSig = await crypto.subtle.sign({ name: "RSA-PSS", saltLength: 32 }, rsaPss.privateKey, strBytes("pss"));
		assert(await crypto.subtle.verify({ name: "RSA-PSS", saltLength: 32 }, rsaPss.publicKey, pssSig, strBytes("pss")) === true, "RSA-PSS verify");

		return 0;
	`)
}

func TestJSTextEncoderDecoder(t *testing.T) {
	runCryptoJSTest(t, "TextEncoder and TextDecoder with Web Crypto", `
		function assert(cond, msg) {
			if (!cond) throw new Error("Assertion failed: " + msg);
		}

		// TextEncoder basics
		const enc = new TextEncoder();
		assert(enc.encoding === "utf-8", "TextEncoder.encoding");
		const u8 = enc.encode("Hello 世界 🚀");
		assert(u8 instanceof Uint8Array, "encode returns Uint8Array");
		assert(u8.byteLength === 17, "UTF-8 byte length: " + u8.byteLength);

		// encodeInto with multi-byte boundary
		const dest = new Uint8Array(7);
		const r = enc.encodeInto("Hello世界", dest);
		assert(r.read === 5 && r.written === 5, "encodeInto must not split multi-byte char");

		// encodeInto with surrogate pair (emoji = 2 UTF-16 code units, 4 UTF-8 bytes)
		const dest2 = new Uint8Array(6);
		const r2 = enc.encodeInto("a🚀b", dest2);
		assert(r2.read === 4 && r2.written === 6, "encodeInto surrogate pair count");

		// TextDecoder basics + BOM + fatal
		const dec = new TextDecoder();
		assert(dec.encoding === "utf-8" && dec.fatal === false && dec.ignoreBOM === false, "TextDecoder defaults");
		assert(dec.decode(u8) === "Hello 世界 🚀", "decode round-trip");
		assert(dec.decode() === "", "decode empty");

		// BOM stripping when ignoreBOM=false vs preserved when ignoreBOM=true
		const withBOM = new Uint8Array([0xEF, 0xBB, 0xBF, 0x61, 0x62]);
		assert(dec.decode(withBOM) === "ab", "BOM stripped by default");
		assert(new TextDecoder("utf-8", { ignoreBOM: true }).decode(withBOM) === "\uFEFFab", "BOM kept with ignoreBOM");

		// Invalid UTF-8: replacement vs fatal
		const badUTF8 = new Uint8Array([0x61, 0xFF, 0x62]);
		assert(dec.decode(badUTF8) === "a\uFFFDb", "lossy replacement");
		let fatalErr = null;
		try { new TextDecoder("utf-8", { fatal: true }).decode(badUTF8); } catch (e) { fatalErr = e; }
		assert(fatalErr instanceof TypeError, "fatal throws TypeError");

		// Unsupported encoding label throws RangeError
		let rangeErr = null;
		try { new TextDecoder("gbk"); } catch (e) { rangeErr = e; }
		assert(rangeErr instanceof RangeError, "unsupported label throws RangeError");

		// End-to-end with crypto.subtle
		const key = await crypto.subtle.generateKey({ name: "AES-GCM", length: 256 }, false, ["encrypt", "decrypt"]);
		const iv = crypto.getRandomValues(new Uint8Array(12));
		const ct = await crypto.subtle.encrypt({ name: "AES-GCM", iv }, key, enc.encode("你好 Web Crypto"));
		const pt = await crypto.subtle.decrypt({ name: "AES-GCM", iv }, key, ct);
		assert(dec.decode(pt) === "你好 Web Crypto", "AES-GCM + TextEncoder/TextDecoder");

		return 0;
	`)
}
