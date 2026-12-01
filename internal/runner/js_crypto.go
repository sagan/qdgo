package runner

import (
	"bytes"
	"crypto"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"hash"
	"math/big"
	"slices"
	"strings"

	"github.com/dop251/goja"
	"github.com/google/uuid"
	"golang.org/x/crypto/hkdf"
	"golang.org/x/crypto/pbkdf2"
)

const maxGetRandomValuesBytes = 65536

type jsCryptoError struct {
	name    string // empty means TypeError
	message string
}

func (e *jsCryptoError) Error() string {
	if e.name == "" {
		return "TypeError: " + e.message
	}
	return e.name + ": " + e.message
}

func newDOMErr(name, msg string) error {
	return &jsCryptoError{name: name, message: msg}
}

func newTypeErr(msg string) error {
	return &jsCryptoError{message: msg}
}

type cryptoKey struct {
	keyType        string // "secret", "public", "private"
	extractable    bool
	algName        string
	hashName       string
	namedCurve     string
	keyBits        int
	modulusLength  int
	publicExponent []byte
	usages         []string

	raw  []byte
	pub  any
	priv any
}

type cryptoState struct {
	vm          *goja.Runtime
	keys        map[*goja.Object]*cryptoKey
	cryptoProto *goja.Object
	subtleProto *goja.Object
	keyProto    *goja.Object
}

func installCryptoGlobals(vm *goja.Runtime) {
	// Install DOMException extending Error if not already defined.
	_, _ = vm.RunString(`
		if (typeof DOMException === 'undefined') {
			class DOMException extends Error {
				constructor(message = '', name = 'Error') {
					super(String(message));
					this.name = String(name);
				}
			}
			globalThis.DOMException = DOMException;
		}
	`)

	state := &cryptoState{
		vm:   vm,
		keys: make(map[*goja.Object]*cryptoKey),
	}

	// Illegal-constructor helpers for Crypto, SubtleCrypto, CryptoKey so instanceof works.
	installIllegalCtor := func(name string) *goja.Object {
		ctorVal := vm.ToValue(func(call goja.ConstructorCall) *goja.Object {
			panic(vm.NewTypeError("Illegal constructor"))
		})
		_ = vm.Set(name, ctorVal)
		ctorObj := ctorVal.ToObject(vm)
		proto := ctorObj.Get("prototype").ToObject(vm)
		return proto
	}

	state.cryptoProto = installIllegalCtor("Crypto")
	state.subtleProto = installIllegalCtor("SubtleCrypto")
	state.keyProto = installIllegalCtor("CryptoKey")

	// Build crypto.subtle
	subtleObj := vm.NewObject()
	_ = subtleObj.SetPrototype(state.subtleProto)
	_ = subtleObj.Set("digest", func(call goja.FunctionCall) goja.Value {
		return state.promiseCall(func() (goja.Value, error) {
			return state.subtleDigest(call.Arguments)
		})
	})
	_ = subtleObj.Set("generateKey", func(call goja.FunctionCall) goja.Value {
		return state.promiseCall(func() (goja.Value, error) {
			return state.subtleGenerateKey(call.Arguments)
		})
	})
	_ = subtleObj.Set("importKey", func(call goja.FunctionCall) goja.Value {
		return state.promiseCall(func() (goja.Value, error) {
			return state.subtleImportKey(call.Arguments)
		})
	})
	_ = subtleObj.Set("exportKey", func(call goja.FunctionCall) goja.Value {
		return state.promiseCall(func() (goja.Value, error) {
			return state.subtleExportKey(call.Arguments)
		})
	})
	_ = subtleObj.Set("sign", func(call goja.FunctionCall) goja.Value {
		return state.promiseCall(func() (goja.Value, error) {
			return state.subtleSign(call.Arguments)
		})
	})
	_ = subtleObj.Set("verify", func(call goja.FunctionCall) goja.Value {
		return state.promiseCall(func() (goja.Value, error) {
			return state.subtleVerify(call.Arguments)
		})
	})
	_ = subtleObj.Set("encrypt", func(call goja.FunctionCall) goja.Value {
		return state.promiseCall(func() (goja.Value, error) {
			return state.subtleEncrypt(call.Arguments)
		})
	})
	_ = subtleObj.Set("decrypt", func(call goja.FunctionCall) goja.Value {
		return state.promiseCall(func() (goja.Value, error) {
			return state.subtleDecrypt(call.Arguments)
		})
	})
	_ = subtleObj.Set("deriveBits", func(call goja.FunctionCall) goja.Value {
		return state.promiseCall(func() (goja.Value, error) {
			return state.subtleDeriveBits(call.Arguments)
		})
	})
	_ = subtleObj.Set("deriveKey", func(call goja.FunctionCall) goja.Value {
		return state.promiseCall(func() (goja.Value, error) {
			return state.subtleDeriveKey(call.Arguments)
		})
	})
	_ = subtleObj.Set("wrapKey", func(call goja.FunctionCall) goja.Value {
		return state.promiseCall(func() (goja.Value, error) {
			return state.subtleWrapKey(call.Arguments)
		})
	})
	_ = subtleObj.Set("unwrapKey", func(call goja.FunctionCall) goja.Value {
		return state.promiseCall(func() (goja.Value, error) {
			return state.subtleUnwrapKey(call.Arguments)
		})
	})

	// Build crypto
	cryptoObj := vm.NewObject()
	_ = cryptoObj.SetPrototype(state.cryptoProto)
	_ = cryptoObj.Set("subtle", subtleObj)
	_ = cryptoObj.Set("randomUUID", func(call goja.FunctionCall) goja.Value {
		u, err := uuid.NewRandom()
		if err != nil {
			panic(state.toJSError(newDOMErr("OperationError", err.Error())))
		}
		return vm.ToValue(u.String())
	})
	_ = cryptoObj.Set("getRandomValues", func(call goja.FunctionCall) goja.Value {
		if len(call.Arguments) == 0 {
			panic(state.toJSError(newTypeErr("Failed to execute 'getRandomValues' on 'Crypto': 1 argument required, but only 0 present.")))
		}
		target := call.Arguments[0]
		slice, err := extractRandomValuesTarget(vm, target)
		if err != nil {
			panic(state.toJSError(err))
		}
		if len(slice) > 0 {
			if _, err := rand.Read(slice); err != nil {
				panic(state.toJSError(newDOMErr("OperationError", err.Error())))
			}
		}
		return target
	})

	_ = vm.Set("crypto", cryptoObj)
}

func (s *cryptoState) toJSError(err error) goja.Value {
	var ce *jsCryptoError
	if errors.As(err, &ce) {
		if ce.name == "" {
			return s.vm.NewTypeError("%s", ce.message)
		}
		ctor, ok := goja.AssertConstructor(s.vm.Get("DOMException"))
		if ok {
			if obj, ctorErr := ctor(nil, s.vm.ToValue(ce.message), s.vm.ToValue(ce.name)); ctorErr == nil {
				return obj
			}
		}
		obj := s.vm.NewGoError(err)
		return obj
	}
	return s.vm.NewGoError(err)
}

func (s *cryptoState) promiseCall(fn func() (goja.Value, error)) goja.Value {
	p, resolve, reject := s.vm.NewPromise()
	val, err := fn()
	if err != nil {
		_ = reject(s.toJSError(err))
	} else {
		_ = resolve(val)
	}
	return s.vm.ToValue(p)
}

func isArrayBufferView(vm *goja.Runtime, v goja.Value) bool {
	if v == nil || goja.IsUndefined(v) || goja.IsNull(v) {
		return false
	}
	abGlobal := vm.Get("ArrayBuffer")
	if abGlobal == nil {
		return false
	}
	isViewFn, ok := goja.AssertFunction(abGlobal.ToObject(vm).Get("isView"))
	if !ok {
		return false
	}
	res, err := isViewFn(abGlobal, v)
	if err != nil {
		return false
	}
	return res.ToBoolean()
}

func extractRandomValuesTarget(vm *goja.Runtime, v goja.Value) ([]byte, error) {
	if !isArrayBufferView(vm, v) {
		return nil, newTypeErr("Failed to execute 'getRandomValues' on 'Crypto': parameter 1 is not of type 'ArrayBufferView'.")
	}
	obj := v.ToObject(vm)
	ctorVal := obj.Get("constructor")
	ctorName := ""
	if ctorVal != nil && !goja.IsUndefined(ctorVal) && !goja.IsNull(ctorVal) {
		if nameVal := ctorVal.ToObject(vm).Get("name"); nameVal != nil && !goja.IsUndefined(nameVal) {
			ctorName = nameVal.String()
		}
	}
	switch ctorName {
	case "Int8Array", "Uint8Array", "Uint8ClampedArray",
		"Int16Array", "Uint16Array",
		"Int32Array", "Uint32Array",
		"BigInt64Array", "BigUint64Array":
	default:
		return nil, newDOMErr("TypeMismatchError", fmt.Sprintf("The provided ArrayBufferView (%s) is not an integer TypedArray.", ctorName))
	}

	bufVal := obj.Get("buffer")
	if bufVal == nil || goja.IsUndefined(bufVal) || goja.IsNull(bufVal) {
		return nil, newTypeErr("Invalid ArrayBufferView: missing buffer")
	}
	ab, ok := bufVal.Export().(goja.ArrayBuffer)
	if !ok {
		return nil, newTypeErr("Invalid ArrayBufferView: buffer is not an ArrayBuffer")
	}
	if ab.Detached() {
		return nil, newDOMErr("InvalidStateError", "The underlying ArrayBuffer is detached.")
	}
	byteOffset := int(obj.Get("byteOffset").ToInteger())
	byteLength := int(obj.Get("byteLength").ToInteger())
	if byteLength > maxGetRandomValuesBytes {
		return nil, newDOMErr("QuotaExceededError", fmt.Sprintf("The ArrayBufferView's byte length (%d) exceeds the number of bytes of entropy available via this API (%d).", byteLength, maxGetRandomValuesBytes))
	}
	raw := ab.Bytes()
	if byteOffset < 0 || byteLength < 0 || byteOffset+byteLength > len(raw) {
		return nil, newDOMErr("OperationError", "ArrayBufferView bounds out of range.")
	}
	return raw[byteOffset : byteOffset+byteLength], nil
}

func extractBufferSource(vm *goja.Runtime, v goja.Value, paramName string) ([]byte, error) {
	if v == nil || goja.IsUndefined(v) || goja.IsNull(v) {
		return nil, newTypeErr(fmt.Sprintf("%s is not a BufferSource.", paramName))
	}
	if ab, ok := v.Export().(goja.ArrayBuffer); ok {
		if ab.Detached() {
			return nil, newTypeErr(fmt.Sprintf("%s ArrayBuffer is detached.", paramName))
		}
		src := ab.Bytes()
		cp := make([]byte, len(src))
		copy(cp, src)
		return cp, nil
	}
	if isArrayBufferView(vm, v) {
		obj := v.ToObject(vm)
		bufVal := obj.Get("buffer")
		if bufVal == nil || goja.IsUndefined(bufVal) || goja.IsNull(bufVal) {
			return nil, newTypeErr(fmt.Sprintf("%s is not a valid ArrayBufferView.", paramName))
		}
		ab, ok := bufVal.Export().(goja.ArrayBuffer)
		if !ok {
			return nil, newTypeErr(fmt.Sprintf("%s buffer is not an ArrayBuffer.", paramName))
		}
		if ab.Detached() {
			return nil, newTypeErr(fmt.Sprintf("%s ArrayBuffer is detached.", paramName))
		}
		byteOffset := int(obj.Get("byteOffset").ToInteger())
		byteLength := int(obj.Get("byteLength").ToInteger())
		raw := ab.Bytes()
		if byteOffset < 0 || byteLength < 0 || byteOffset+byteLength > len(raw) {
			return nil, newDOMErr("OperationError", fmt.Sprintf("%s ArrayBufferView bounds out of range.", paramName))
		}
		cp := make([]byte, byteLength)
		copy(cp, raw[byteOffset:byteOffset+byteLength])
		return cp, nil
	}
	return nil, newTypeErr(fmt.Sprintf("%s is not an ArrayBuffer or ArrayBufferView.", paramName))
}

func canonicalAlgName(name string) string {
	switch strings.ToUpper(strings.TrimSpace(name)) {
	case "SHA-1":
		return "SHA-1"
	case "SHA-256":
		return "SHA-256"
	case "SHA-384":
		return "SHA-384"
	case "SHA-512":
		return "SHA-512"
	case "HMAC":
		return "HMAC"
	case "AES-GCM":
		return "AES-GCM"
	case "AES-CBC":
		return "AES-CBC"
	case "AES-CTR":
		return "AES-CTR"
	case "AES-KW":
		return "AES-KW"
	case "PBKDF2":
		return "PBKDF2"
	case "HKDF":
		return "HKDF"
	case "RSASSA-PKCS1-V1_5":
		return "RSASSA-PKCS1-v1_5"
	case "RSA-PSS":
		return "RSA-PSS"
	case "RSA-OAEP":
		return "RSA-OAEP"
	case "ECDSA":
		return "ECDSA"
	case "ECDH":
		return "ECDH"
	case "ED25519":
		return "Ed25519"
	case "X25519":
		return "X25519"
	default:
		return strings.TrimSpace(name)
	}
}

func parseAlgorithm(vm *goja.Runtime, v goja.Value) (string, *goja.Object, error) {
	if v == nil || goja.IsUndefined(v) || goja.IsNull(v) {
		return "", nil, newTypeErr("Algorithm is required.")
	}
	if _, ok := v.(*goja.Object); !ok {
		return canonicalAlgName(v.String()), nil, nil
	}
	obj := v.ToObject(vm)
	nameVal := obj.Get("name")
	if nameVal == nil || goja.IsUndefined(nameVal) || goja.IsNull(nameVal) {
		return "", nil, newTypeErr("Algorithm.name is required.")
	}
	return canonicalAlgName(nameVal.String()), obj, nil
}

type hashSpec struct {
	name     string
	newHash  func() hash.Hash
	size     int
	blockLen int
}

func parseHashSpec(vm *goja.Runtime, v goja.Value) (hashSpec, error) {
	name, _, err := parseAlgorithm(vm, v)
	if err != nil {
		return hashSpec{}, err
	}
	return hashSpecByName(name)
}

func hashSpecByName(name string) (hashSpec, error) {
	switch canonicalAlgName(name) {
	case "SHA-1":
		return hashSpec{name: "SHA-1", newHash: sha1.New, size: sha1.Size, blockLen: 64}, nil
	case "SHA-256":
		return hashSpec{name: "SHA-256", newHash: sha256.New, size: sha256.Size, blockLen: 64}, nil
	case "SHA-384":
		return hashSpec{name: "SHA-384", newHash: sha512.New384, size: sha512.Size384, blockLen: 128}, nil
	case "SHA-512":
		return hashSpec{name: "SHA-512", newHash: sha512.New, size: sha512.Size, blockLen: 128}, nil
	default:
		return hashSpec{}, newDOMErr("NotSupportedError", fmt.Sprintf("Unrecognized algorithm name: %s", name))
	}
}

func parseUsages(vm *goja.Runtime, v goja.Value) ([]string, error) {
	if v == nil || goja.IsUndefined(v) || goja.IsNull(v) {
		return nil, newTypeErr("keyUsages must be an iterable of strings.")
	}
	obj, ok := v.(*goja.Object)
	if !ok {
		return nil, newTypeErr("keyUsages must be an array.")
	}
	lenVal := obj.Get("length")
	if lenVal == nil || goja.IsUndefined(lenVal) {
		return nil, newTypeErr("keyUsages must be an array.")
	}
	n := int(lenVal.ToInteger())
	var out []string
	seen := make(map[string]bool)
	for i := 0; i < n; i++ {
		item := obj.Get(fmt.Sprintf("%d", i))
		if item == nil || goja.IsUndefined(item) {
			continue
		}
		u := item.String()
		switch u {
		case "encrypt", "decrypt", "sign", "verify", "deriveKey", "deriveBits", "wrapKey", "unwrapKey":
		default:
			return nil, newTypeErr(fmt.Sprintf("Invalid key usage: %q", u))
		}
		if !seen[u] {
			seen[u] = true
			out = append(out, u)
		}
	}
	return out, nil
}

func validateUsages(usages []string, allowed []string, allowEmpty bool) error {
	if !allowEmpty && len(usages) == 0 {
		return newDOMErr("SyntaxError", "Usages cannot be empty when creating a key.")
	}
	for _, u := range usages {
		if !slices.Contains(allowed, u) {
			return newDOMErr("SyntaxError", fmt.Sprintf("Cannot create a key using the specified key usages (%s).", u))
		}
	}
	return nil
}

func filterUsages(usages []string, allowed []string) []string {
	var out []string
	for _, u := range usages {
		if slices.Contains(allowed, u) {
			out = append(out, u)
		}
	}
	return out
}

func (s *cryptoState) buildKeyObject(k *cryptoKey) *goja.Object {
	obj := s.vm.NewObject()
	_ = obj.SetPrototype(s.keyProto)
	_ = obj.Set("type", k.keyType)
	_ = obj.Set("extractable", k.extractable)

	algObj := s.vm.NewObject()
	_ = algObj.Set("name", k.algName)
	switch k.algName {
	case "HMAC":
		hObj := s.vm.NewObject()
		_ = hObj.Set("name", k.hashName)
		_ = algObj.Set("hash", hObj)
		_ = algObj.Set("length", k.keyBits)
	case "AES-GCM", "AES-CBC", "AES-CTR", "AES-KW":
		_ = algObj.Set("length", k.keyBits)
	case "ECDSA", "ECDH":
		_ = algObj.Set("namedCurve", k.namedCurve)
	case "RSASSA-PKCS1-v1_5", "RSA-PSS", "RSA-OAEP":
		_ = algObj.Set("modulusLength", k.modulusLength)
		exp := make([]byte, len(k.publicExponent))
		copy(exp, k.publicExponent)
		u8Ctor, _ := goja.AssertConstructor(s.vm.Get("Uint8Array"))
		if u8Ctor != nil {
			ab := s.vm.NewArrayBuffer(exp)
			if u8, err := u8Ctor(nil, s.vm.ToValue(ab)); err == nil {
				_ = algObj.Set("publicExponent", u8)
			}
		}
		hObj := s.vm.NewObject()
		_ = hObj.Set("name", k.hashName)
		_ = algObj.Set("hash", hObj)
	}
	_ = obj.Set("algorithm", algObj)

	usagesArr := make([]string, len(k.usages))
	copy(usagesArr, k.usages)
	_ = obj.Set("usages", usagesArr)

	s.keys[obj] = k
	return obj
}

func (s *cryptoState) getKey(v goja.Value, paramName string) (*cryptoKey, error) {
	if v == nil || goja.IsUndefined(v) || goja.IsNull(v) {
		return nil, newTypeErr(fmt.Sprintf("%s is not a CryptoKey.", paramName))
	}
	obj, ok := v.(*goja.Object)
	if !ok {
		return nil, newTypeErr(fmt.Sprintf("%s is not a CryptoKey.", paramName))
	}
	k, exists := s.keys[obj]
	if !exists {
		return nil, newTypeErr(fmt.Sprintf("%s is not a CryptoKey.", paramName))
	}
	return k, nil
}

func (k *cryptoKey) hasUsage(usage string) bool {
	return slices.Contains(k.usages, usage)
}

func requireOpKey(k *cryptoKey, algName, usage string) error {
	if k.algName != algName {
		return newDOMErr("InvalidAccessError", fmt.Sprintf("Key algorithm %q does not match requested algorithm %q.", k.algName, algName))
	}
	if !k.hasUsage(usage) {
		return newDOMErr("InvalidAccessError", fmt.Sprintf("Key does not support the %q operation.", usage))
	}
	return nil
}

// --- digest ---

func (s *cryptoState) subtleDigest(args []goja.Value) (goja.Value, error) {
	if len(args) < 2 {
		return nil, newTypeErr("Failed to execute 'digest' on 'SubtleCrypto': 2 arguments required.")
	}
	hs, err := parseHashSpec(s.vm, args[0])
	if err != nil {
		return nil, err
	}
	data, err := extractBufferSource(s.vm, args[1], "data")
	if err != nil {
		return nil, err
	}
	h := hs.newHash()
	_, _ = h.Write(data)
	sum := h.Sum(nil)
	return s.vm.ToValue(s.vm.NewArrayBuffer(sum)), nil
}

// --- generateKey ---

func (s *cryptoState) subtleGenerateKey(args []goja.Value) (goja.Value, error) {
	if len(args) < 3 {
		return nil, newTypeErr("Failed to execute 'generateKey' on 'SubtleCrypto': 3 arguments required.")
	}
	algName, algObj, err := parseAlgorithm(s.vm, args[0])
	if err != nil {
		return nil, err
	}
	extractable := args[1].ToBoolean()
	usages, err := parseUsages(s.vm, args[2])
	if err != nil {
		return nil, err
	}

	switch algName {
	case "HMAC":
		if algObj == nil {
			return nil, newTypeErr("HMAC generateKey requires an algorithm object with hash.")
		}
		hs, err := parseHashSpec(s.vm, algObj.Get("hash"))
		if err != nil {
			return nil, err
		}
		if err := validateUsages(usages, []string{"sign", "verify"}, false); err != nil {
			return nil, err
		}
		lengthBits := hs.blockLen * 8
		if lenVal := algObj.Get("length"); lenVal != nil && !goja.IsUndefined(lenVal) && !goja.IsNull(lenVal) {
			lengthBits = int(lenVal.ToInteger())
		}
		if lengthBits <= 0 {
			return nil, newDOMErr("OperationError", "HMAC key length must be positive.")
		}
		raw := make([]byte, (lengthBits+7)/8)
		if _, err := rand.Read(raw); err != nil {
			return nil, newDOMErr("OperationError", err.Error())
		}
		k := &cryptoKey{
			keyType:     "secret",
			extractable: extractable,
			algName:     "HMAC",
			hashName:    hs.name,
			keyBits:     lengthBits,
			usages:      usages,
			raw:         raw,
		}
		return s.buildKeyObject(k), nil

	case "AES-GCM", "AES-CBC", "AES-CTR", "AES-KW":
		if algObj == nil {
			return nil, newTypeErr(algName + " generateKey requires an algorithm object with length.")
		}
		allowed := []string{"encrypt", "decrypt", "wrapKey", "unwrapKey"}
		if algName == "AES-KW" {
			allowed = []string{"wrapKey", "unwrapKey"}
		}
		if err := validateUsages(usages, allowed, false); err != nil {
			return nil, err
		}
		lenVal := algObj.Get("length")
		if lenVal == nil || goja.IsUndefined(lenVal) || goja.IsNull(lenVal) {
			return nil, newTypeErr("AES key length is required.")
		}
		lengthBits := int(lenVal.ToInteger())
		if lengthBits != 128 && lengthBits != 192 && lengthBits != 256 {
			return nil, newDOMErr("OperationError", fmt.Sprintf("AES key length must be 128, 192, or 256 bits, got %d.", lengthBits))
		}
		raw := make([]byte, lengthBits/8)
		if _, err := rand.Read(raw); err != nil {
			return nil, newDOMErr("OperationError", err.Error())
		}
		k := &cryptoKey{
			keyType:     "secret",
			extractable: extractable,
			algName:     algName,
			keyBits:     lengthBits,
			usages:      usages,
			raw:         raw,
		}
		return s.buildKeyObject(k), nil

	case "ECDSA", "ECDH":
		if algObj == nil {
			return nil, newTypeErr(algName + " generateKey requires an algorithm object with namedCurve.")
		}
		curveVal := algObj.Get("namedCurve")
		if curveVal == nil || goja.IsUndefined(curveVal) || goja.IsNull(curveVal) {
			return nil, newTypeErr("namedCurve is required.")
		}
		curveName := curveVal.String()
		var pubAllowed, privAllowed []string
		if algName == "ECDSA" {
			pubAllowed = []string{"verify"}
			privAllowed = []string{"sign"}
		} else {
			pubAllowed = nil
			privAllowed = []string{"deriveKey", "deriveBits"}
		}
		allAllowed := append(append([]string(nil), pubAllowed...), privAllowed...)
		if err := validateUsages(usages, allAllowed, false); err != nil {
			return nil, err
		}
		privUsages := filterUsages(usages, privAllowed)
		if len(privUsages) == 0 {
			return nil, newDOMErr("SyntaxError", "Private key usages cannot be empty.")
		}
		pubUsages := filterUsages(usages, pubAllowed)

		var pubAny, privAny any
		if algName == "ECDSA" {
			curve, err := ellipticCurveByName(curveName)
			if err != nil {
				return nil, err
			}
			priv, err := ecdsa.GenerateKey(curve, rand.Reader)
			if err != nil {
				return nil, newDOMErr("OperationError", err.Error())
			}
			privAny = priv
			pubAny = &priv.PublicKey
		} else {
			curve, err := ecdhCurveByName(curveName)
			if err != nil {
				return nil, err
			}
			priv, err := curve.GenerateKey(rand.Reader)
			if err != nil {
				return nil, newDOMErr("OperationError", err.Error())
			}
			privAny = priv
			pubAny = priv.PublicKey()
		}
		return s.buildKeyPair(algName, "", curveName, 0, nil, extractable, pubUsages, privUsages, pubAny, privAny), nil

	case "Ed25519":
		if err := validateUsages(usages, []string{"sign", "verify"}, false); err != nil {
			return nil, err
		}
		privUsages := filterUsages(usages, []string{"sign"})
		if len(privUsages) == 0 {
			return nil, newDOMErr("SyntaxError", "Private key usages cannot be empty.")
		}
		pubUsages := filterUsages(usages, []string{"verify"})
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return nil, newDOMErr("OperationError", err.Error())
		}
		return s.buildKeyPair("Ed25519", "", "", 0, nil, extractable, pubUsages, privUsages, pub, priv), nil

	case "X25519":
		if err := validateUsages(usages, []string{"deriveKey", "deriveBits"}, false); err != nil {
			return nil, err
		}
		privUsages := filterUsages(usages, []string{"deriveKey", "deriveBits"})
		priv, err := ecdh.X25519().GenerateKey(rand.Reader)
		if err != nil {
			return nil, newDOMErr("OperationError", err.Error())
		}
		return s.buildKeyPair("X25519", "", "", 0, nil, extractable, nil, privUsages, priv.PublicKey(), priv), nil

	case "RSASSA-PKCS1-v1_5", "RSA-PSS", "RSA-OAEP":
		if algObj == nil {
			return nil, newTypeErr(algName + " generateKey requires an algorithm object.")
		}
		var pubAllowed, privAllowed []string
		if algName == "RSA-OAEP" {
			pubAllowed = []string{"encrypt", "wrapKey"}
			privAllowed = []string{"decrypt", "unwrapKey"}
		} else {
			pubAllowed = []string{"verify"}
			privAllowed = []string{"sign"}
		}
		allAllowed := append(append([]string(nil), pubAllowed...), privAllowed...)
		if err := validateUsages(usages, allAllowed, false); err != nil {
			return nil, err
		}
		privUsages := filterUsages(usages, privAllowed)
		if len(privUsages) == 0 {
			return nil, newDOMErr("SyntaxError", "Private key usages cannot be empty.")
		}
		pubUsages := filterUsages(usages, pubAllowed)

		hs, err := parseHashSpec(s.vm, algObj.Get("hash"))
		if err != nil {
			return nil, err
		}
		modVal := algObj.Get("modulusLength")
		if modVal == nil || goja.IsUndefined(modVal) || goja.IsNull(modVal) {
			return nil, newTypeErr("modulusLength is required.")
		}
		modLen := int(modVal.ToInteger())
		if modLen < 256 || modLen > 16384 {
			return nil, newDOMErr("OperationError", fmt.Sprintf("Unsupported RSA modulusLength: %d.", modLen))
		}
		expBytes, err := extractBufferSource(s.vm, algObj.Get("publicExponent"), "publicExponent")
		if err != nil {
			return nil, err
		}
		expInt := new(big.Int).SetBytes(expBytes)
		if expInt.Cmp(big.NewInt(65537)) != 0 {
			return nil, newDOMErr("NotSupportedError", "Only publicExponent 65537 ([0x01, 0x00, 0x01]) is supported.")
		}
		priv, err := rsa.GenerateKey(rand.Reader, modLen)
		if err != nil {
			return nil, newDOMErr("OperationError", err.Error())
		}
		return s.buildKeyPair(algName, hs.name, "", modLen, []byte{1, 0, 1}, extractable, pubUsages, privUsages, &priv.PublicKey, priv), nil

	default:
		return nil, newDOMErr("NotSupportedError", fmt.Sprintf("Unrecognized algorithm name: %s", algName))
	}
}

func (s *cryptoState) buildKeyPair(
	algName, hashName, namedCurve string,
	modLen int, pubExp []byte,
	privExtractable bool,
	pubUsages, privUsages []string,
	pubAny, privAny any,
) *goja.Object {
	pubKey := &cryptoKey{
		keyType:        "public",
		extractable:    true,
		algName:        algName,
		hashName:       hashName,
		namedCurve:     namedCurve,
		modulusLength:  modLen,
		publicExponent: pubExp,
		usages:         pubUsages,
		pub:            pubAny,
	}
	privKey := &cryptoKey{
		keyType:        "private",
		extractable:    privExtractable,
		algName:        algName,
		hashName:       hashName,
		namedCurve:     namedCurve,
		modulusLength:  modLen,
		publicExponent: pubExp,
		usages:         privUsages,
		priv:           privAny,
	}
	pair := s.vm.NewObject()
	_ = pair.Set("publicKey", s.buildKeyObject(pubKey))
	_ = pair.Set("privateKey", s.buildKeyObject(privKey))
	return pair
}

// --- importKey ---

func (s *cryptoState) subtleImportKey(args []goja.Value) (goja.Value, error) {
	if len(args) < 5 {
		return nil, newTypeErr("Failed to execute 'importKey' on 'SubtleCrypto': 5 arguments required.")
	}
	format := args[0].String()
	keyDataVal := args[1]
	algName, algObj, err := parseAlgorithm(s.vm, args[2])
	if err != nil {
		return nil, err
	}
	extractable := args[3].ToBoolean()
	usages, err := parseUsages(s.vm, args[4])
	if err != nil {
		return nil, err
	}

	switch format {
	case "raw", "pkcs8", "spki", "jwk":
	default:
		return nil, newTypeErr(fmt.Sprintf("Invalid key format %q.", format))
	}

	switch algName {
	case "PBKDF2", "HKDF":
		if format != "raw" {
			return nil, newDOMErr("NotSupportedError", fmt.Sprintf("%s only supports 'raw' key format.", algName))
		}
		if extractable {
			return nil, newDOMErr("SyntaxError", fmt.Sprintf("%s keys must not be extractable.", algName))
		}
		if err := validateUsages(usages, []string{"deriveKey", "deriveBits"}, false); err != nil {
			return nil, err
		}
		raw, err := extractBufferSource(s.vm, keyDataVal, "keyData")
		if err != nil {
			return nil, err
		}
		return s.buildKeyObject(&cryptoKey{
			keyType:     "secret",
			extractable: false,
			algName:     algName,
			usages:      usages,
			raw:         raw,
		}), nil

	case "HMAC":
		if algObj == nil {
			return nil, newTypeErr("HMAC importKey requires an algorithm object with hash.")
		}
		hs, err := parseHashSpec(s.vm, algObj.Get("hash"))
		if err != nil {
			return nil, err
		}
		if err := validateUsages(usages, []string{"sign", "verify"}, false); err != nil {
			return nil, err
		}
		var raw []byte
		switch format {
		case "raw":
			raw, err = extractBufferSource(s.vm, keyDataVal, "keyData")
			if err != nil {
				return nil, err
			}
		case "jwk":
			jwk, err := parseJWKObject(s.vm, keyDataVal)
			if err != nil {
				return nil, err
			}
			if jwk.kty != "oct" {
				return nil, newDOMErr("DataError", "JWK kty must be 'oct' for HMAC.")
			}
			if err := checkJWKCommon(jwk, extractable, usages); err != nil {
				return nil, err
			}
			if jwk.alg != "" && jwk.alg != hmacJWKAlg(hs.name) {
				return nil, newDOMErr("DataError", fmt.Sprintf("JWK alg %q does not match hash %q.", jwk.alg, hs.name))
			}
			raw, err = decodeB64URL(jwk.k)
			if err != nil {
				return nil, newDOMErr("DataError", "Invalid JWK 'k' field.")
			}
		default:
			return nil, newDOMErr("NotSupportedError", fmt.Sprintf("Unsupported format %q for HMAC.", format))
		}
		if len(raw) == 0 {
			return nil, newDOMErr("DataError", "HMAC key data cannot be empty.")
		}
		keyBits := len(raw) * 8
		if lenVal := algObj.Get("length"); lenVal != nil && !goja.IsUndefined(lenVal) && !goja.IsNull(lenVal) {
			reqBits := int(lenVal.ToInteger())
			if reqBits <= 0 || reqBits > keyBits || reqBits <= keyBits-8 {
				return nil, newDOMErr("DataError", "Invalid HMAC length parameter.")
			}
			keyBits = reqBits
		}
		return s.buildKeyObject(&cryptoKey{
			keyType:     "secret",
			extractable: extractable,
			algName:     "HMAC",
			hashName:    hs.name,
			keyBits:     keyBits,
			usages:      usages,
			raw:         raw,
		}), nil

	case "AES-GCM", "AES-CBC", "AES-CTR", "AES-KW":
		allowed := []string{"encrypt", "decrypt", "wrapKey", "unwrapKey"}
		if algName == "AES-KW" {
			allowed = []string{"wrapKey", "unwrapKey"}
		}
		if err := validateUsages(usages, allowed, false); err != nil {
			return nil, err
		}
		var raw []byte
		switch format {
		case "raw":
			raw, err = extractBufferSource(s.vm, keyDataVal, "keyData")
			if err != nil {
				return nil, err
			}
		case "jwk":
			jwk, err := parseJWKObject(s.vm, keyDataVal)
			if err != nil {
				return nil, err
			}
			if jwk.kty != "oct" {
				return nil, newDOMErr("DataError", "JWK kty must be 'oct' for AES.")
			}
			if err := checkJWKCommon(jwk, extractable, usages); err != nil {
				return nil, err
			}
			raw, err = decodeB64URL(jwk.k)
			if err != nil {
				return nil, newDOMErr("DataError", "Invalid JWK 'k' field.")
			}
			if jwk.alg != "" && jwk.alg != aesJWKAlg(algName, len(raw)*8) {
				return nil, newDOMErr("DataError", fmt.Sprintf("JWK alg %q does not match algorithm %q.", jwk.alg, algName))
			}
		default:
			return nil, newDOMErr("NotSupportedError", fmt.Sprintf("Unsupported format %q for %s.", format, algName))
		}
		if len(raw) != 16 && len(raw) != 24 && len(raw) != 32 {
			return nil, newDOMErr("DataError", fmt.Sprintf("AES key must be 128, 192, or 256 bits, got %d bytes.", len(raw)))
		}
		return s.buildKeyObject(&cryptoKey{
			keyType:     "secret",
			extractable: extractable,
			algName:     algName,
			keyBits:     len(raw) * 8,
			usages:      usages,
			raw:         raw,
		}), nil

	case "ECDSA", "ECDH":
		if algObj == nil {
			return nil, newTypeErr(algName + " importKey requires an algorithm object with namedCurve.")
		}
		curveVal := algObj.Get("namedCurve")
		if curveVal == nil || goja.IsUndefined(curveVal) || goja.IsNull(curveVal) {
			return nil, newTypeErr("namedCurve is required.")
		}
		curveName := curveVal.String()
		return s.importECKey(format, keyDataVal, algName, curveName, extractable, usages)

	case "Ed25519":
		return s.importEd25519Key(format, keyDataVal, extractable, usages)

	case "X25519":
		return s.importX25519Key(format, keyDataVal, extractable, usages)

	case "RSASSA-PKCS1-v1_5", "RSA-PSS", "RSA-OAEP":
		if algObj == nil {
			return nil, newTypeErr(algName + " importKey requires an algorithm object with hash.")
		}
		hs, err := parseHashSpec(s.vm, algObj.Get("hash"))
		if err != nil {
			return nil, err
		}
		return s.importRSAKey(format, keyDataVal, algName, hs.name, extractable, usages)

	default:
		return nil, newDOMErr("NotSupportedError", fmt.Sprintf("Unrecognized algorithm name: %s", algName))
	}
}

func (s *cryptoState) importECKey(format string, keyDataVal goja.Value, algName, curveName string, extractable bool, usages []string) (*goja.Object, error) {
	curve, err := ellipticCurveByName(curveName)
	if err != nil {
		return nil, err
	}
	coordLen := (curve.Params().BitSize + 7) / 8
	var pubAllowed, privAllowed []string
	if algName == "ECDSA" {
		pubAllowed = []string{"verify"}
		privAllowed = []string{"sign"}
	} else {
		pubAllowed = nil
		privAllowed = []string{"deriveKey", "deriveBits"}
	}

	switch format {
	case "raw":
		if err := validateUsages(usages, pubAllowed, true); err != nil {
			return nil, err
		}
		raw, err := extractBufferSource(s.vm, keyDataVal, "keyData")
		if err != nil {
			return nil, err
		}
		if len(raw) != 1+2*coordLen || raw[0] != 0x04 {
			return nil, newDOMErr("DataError", "Invalid uncompressed EC public key.")
		}
		var pubAny any
		if algName == "ECDH" {
			ecdhCurve, _ := ecdhCurveByName(curveName)
			pub, err := ecdhCurve.NewPublicKey(raw)
			if err != nil {
				return nil, newDOMErr("DataError", err.Error())
			}
			pubAny = pub
		} else {
			x := new(big.Int).SetBytes(raw[1 : 1+coordLen])
			y := new(big.Int).SetBytes(raw[1+coordLen:])
			if !curve.IsOnCurve(x, y) {
				return nil, newDOMErr("DataError", "EC public key point is not on curve.")
			}
			pubAny = &ecdsa.PublicKey{Curve: curve, X: x, Y: y}
		}
		return s.buildKeyObject(&cryptoKey{
			keyType:     "public",
			extractable: extractable,
			algName:     algName,
			namedCurve:  curveName,
			usages:      usages,
			pub:         pubAny,
		}), nil

	case "spki":
		if err := validateUsages(usages, pubAllowed, true); err != nil {
			return nil, err
		}
		der, err := extractBufferSource(s.vm, keyDataVal, "keyData")
		if err != nil {
			return nil, err
		}
		parsed, err := x509.ParsePKIXPublicKey(der)
		if err != nil {
			return nil, newDOMErr("DataError", "Invalid SPKI EC public key.")
		}
		ecPub, ok := parsed.(*ecdsa.PublicKey)
		if !ok || ecPub.Curve != curve {
			return nil, newDOMErr("DataError", "SPKI key curve does not match namedCurve.")
		}
		var pubAny any = ecPub
		if algName == "ECDH" {
			pub, err := ecPub.ECDH()
			if err != nil {
				return nil, newDOMErr("DataError", err.Error())
			}
			pubAny = pub
		}
		return s.buildKeyObject(&cryptoKey{
			keyType:     "public",
			extractable: extractable,
			algName:     algName,
			namedCurve:  curveName,
			usages:      usages,
			pub:         pubAny,
		}), nil

	case "pkcs8":
		if err := validateUsages(usages, privAllowed, false); err != nil {
			return nil, err
		}
		der, err := extractBufferSource(s.vm, keyDataVal, "keyData")
		if err != nil {
			return nil, err
		}
		parsed, err := x509.ParsePKCS8PrivateKey(der)
		if err != nil {
			return nil, newDOMErr("DataError", "Invalid PKCS8 EC private key.")
		}
		ecPriv, ok := parsed.(*ecdsa.PrivateKey)
		if !ok || ecPriv.Curve != curve {
			return nil, newDOMErr("DataError", "PKCS8 key curve does not match namedCurve.")
		}
		var privAny any = ecPriv
		if algName == "ECDH" {
			priv, err := ecPriv.ECDH()
			if err != nil {
				return nil, newDOMErr("DataError", err.Error())
			}
			privAny = priv
		}
		return s.buildKeyObject(&cryptoKey{
			keyType:     "private",
			extractable: extractable,
			algName:     algName,
			namedCurve:  curveName,
			usages:      usages,
			priv:        privAny,
		}), nil

	case "jwk":
		jwk, err := parseJWKObject(s.vm, keyDataVal)
		if err != nil {
			return nil, err
		}
		if jwk.kty != "EC" || jwk.crv != curveName {
			return nil, newDOMErr("DataError", "JWK kty/crv mismatch.")
		}
		if err := checkJWKCommon(jwk, extractable, usages); err != nil {
			return nil, err
		}
		xBytes, err1 := decodeB64URL(jwk.x)
		yBytes, err2 := decodeB64URL(jwk.y)
		if err1 != nil || err2 != nil || len(xBytes) != coordLen || len(yBytes) != coordLen {
			return nil, newDOMErr("DataError", "Invalid JWK EC coordinates.")
		}
		x := new(big.Int).SetBytes(xBytes)
		y := new(big.Int).SetBytes(yBytes)
		if !curve.IsOnCurve(x, y) {
			return nil, newDOMErr("DataError", "JWK EC point is not on curve.")
		}
		if jwk.d != "" {
			if err := validateUsages(usages, privAllowed, false); err != nil {
				return nil, err
			}
			dBytes, err := decodeB64URL(jwk.d)
			if err != nil || len(dBytes) != coordLen {
				return nil, newDOMErr("DataError", "Invalid JWK EC private scalar.")
			}
			d := new(big.Int).SetBytes(dBytes)
			ecPriv := &ecdsa.PrivateKey{
				PublicKey: ecdsa.PublicKey{Curve: curve, X: x, Y: y},
				D:         d,
			}
			var privAny any = ecPriv
			if algName == "ECDH" {
				ecdhPriv, err := ecPriv.ECDH()
				if err != nil {
					return nil, newDOMErr("DataError", err.Error())
				}
				privAny = ecdhPriv
			}
			return s.buildKeyObject(&cryptoKey{
				keyType:     "private",
				extractable: extractable,
				algName:     algName,
				namedCurve:  curveName,
				usages:      usages,
				priv:        privAny,
			}), nil
		}
		if err := validateUsages(usages, pubAllowed, true); err != nil {
			return nil, err
		}
		var pubAny any = &ecdsa.PublicKey{Curve: curve, X: x, Y: y}
		if algName == "ECDH" {
			raw := make([]byte, 1+2*coordLen)
			raw[0] = 0x04
			copy(raw[1:], xBytes)
			copy(raw[1+coordLen:], yBytes)
			ecdhCurve, _ := ecdhCurveByName(curveName)
			pub, err := ecdhCurve.NewPublicKey(raw)
			if err != nil {
				return nil, newDOMErr("DataError", err.Error())
			}
			pubAny = pub
		}
		return s.buildKeyObject(&cryptoKey{
			keyType:     "public",
			extractable: extractable,
			algName:     algName,
			namedCurve:  curveName,
			usages:      usages,
			pub:         pubAny,
		}), nil
	}
	return nil, newDOMErr("NotSupportedError", "Unsupported key format.")
}

func (s *cryptoState) importEd25519Key(format string, keyDataVal goja.Value, extractable bool, usages []string) (*goja.Object, error) {
	switch format {
	case "raw":
		if err := validateUsages(usages, []string{"verify"}, true); err != nil {
			return nil, err
		}
		raw, err := extractBufferSource(s.vm, keyDataVal, "keyData")
		if err != nil {
			return nil, err
		}
		if len(raw) != ed25519.PublicKeySize {
			return nil, newDOMErr("DataError", "Invalid Ed25519 public key length.")
		}
		return s.buildKeyObject(&cryptoKey{
			keyType:     "public",
			extractable: extractable,
			algName:     "Ed25519",
			usages:      usages,
			pub:         ed25519.PublicKey(raw),
		}), nil
	case "spki":
		if err := validateUsages(usages, []string{"verify"}, true); err != nil {
			return nil, err
		}
		der, err := extractBufferSource(s.vm, keyDataVal, "keyData")
		if err != nil {
			return nil, err
		}
		parsed, err := x509.ParsePKIXPublicKey(der)
		if err != nil {
			return nil, newDOMErr("DataError", "Invalid SPKI Ed25519 public key.")
		}
		pub, ok := parsed.(ed25519.PublicKey)
		if !ok {
			return nil, newDOMErr("DataError", "SPKI key is not Ed25519.")
		}
		return s.buildKeyObject(&cryptoKey{
			keyType:     "public",
			extractable: extractable,
			algName:     "Ed25519",
			usages:      usages,
			pub:         pub,
		}), nil
	case "pkcs8":
		if err := validateUsages(usages, []string{"sign"}, false); err != nil {
			return nil, err
		}
		der, err := extractBufferSource(s.vm, keyDataVal, "keyData")
		if err != nil {
			return nil, err
		}
		parsed, err := x509.ParsePKCS8PrivateKey(der)
		if err != nil {
			return nil, newDOMErr("DataError", "Invalid PKCS8 Ed25519 private key.")
		}
		priv, ok := parsed.(ed25519.PrivateKey)
		if !ok {
			return nil, newDOMErr("DataError", "PKCS8 key is not Ed25519.")
		}
		return s.buildKeyObject(&cryptoKey{
			keyType:     "private",
			extractable: extractable,
			algName:     "Ed25519",
			usages:      usages,
			priv:        priv,
		}), nil
	case "jwk":
		jwk, err := parseJWKObject(s.vm, keyDataVal)
		if err != nil {
			return nil, err
		}
		if jwk.kty != "OKP" || jwk.crv != "Ed25519" {
			return nil, newDOMErr("DataError", "JWK kty/crv must be OKP/Ed25519.")
		}
		if err := checkJWKCommon(jwk, extractable, usages); err != nil {
			return nil, err
		}
		xBytes, err := decodeB64URL(jwk.x)
		if err != nil || len(xBytes) != ed25519.PublicKeySize {
			return nil, newDOMErr("DataError", "Invalid JWK Ed25519 x.")
		}
		if jwk.d != "" {
			if err := validateUsages(usages, []string{"sign"}, false); err != nil {
				return nil, err
			}
			dBytes, err := decodeB64URL(jwk.d)
			if err != nil || len(dBytes) != ed25519.SeedSize {
				return nil, newDOMErr("DataError", "Invalid JWK Ed25519 d.")
			}
			priv := ed25519.NewKeyFromSeed(dBytes)
			return s.buildKeyObject(&cryptoKey{
				keyType:     "private",
				extractable: extractable,
				algName:     "Ed25519",
				usages:      usages,
				priv:        priv,
			}), nil
		}
		if err := validateUsages(usages, []string{"verify"}, true); err != nil {
			return nil, err
		}
		return s.buildKeyObject(&cryptoKey{
			keyType:     "public",
			extractable: extractable,
			algName:     "Ed25519",
			usages:      usages,
			pub:         ed25519.PublicKey(xBytes),
		}), nil
	}
	return nil, newDOMErr("NotSupportedError", "Unsupported key format.")
}

func (s *cryptoState) importX25519Key(format string, keyDataVal goja.Value, extractable bool, usages []string) (*goja.Object, error) {
	switch format {
	case "raw":
		if err := validateUsages(usages, nil, true); err != nil {
			return nil, err
		}
		raw, err := extractBufferSource(s.vm, keyDataVal, "keyData")
		if err != nil {
			return nil, err
		}
		pub, err := ecdh.X25519().NewPublicKey(raw)
		if err != nil {
			return nil, newDOMErr("DataError", "Invalid X25519 public key.")
		}
		return s.buildKeyObject(&cryptoKey{
			keyType:     "public",
			extractable: extractable,
			algName:     "X25519",
			usages:      usages,
			pub:         pub,
		}), nil
	case "spki":
		if err := validateUsages(usages, nil, true); err != nil {
			return nil, err
		}
		der, err := extractBufferSource(s.vm, keyDataVal, "keyData")
		if err != nil {
			return nil, err
		}
		parsed, err := x509.ParsePKIXPublicKey(der)
		if err != nil {
			return nil, newDOMErr("DataError", "Invalid SPKI X25519 public key.")
		}
		pub, ok := parsed.(*ecdh.PublicKey)
		if !ok || pub.Curve() != ecdh.X25519() {
			return nil, newDOMErr("DataError", "SPKI key is not X25519.")
		}
		return s.buildKeyObject(&cryptoKey{
			keyType:     "public",
			extractable: extractable,
			algName:     "X25519",
			usages:      usages,
			pub:         pub,
		}), nil
	case "pkcs8":
		if err := validateUsages(usages, []string{"deriveKey", "deriveBits"}, false); err != nil {
			return nil, err
		}
		der, err := extractBufferSource(s.vm, keyDataVal, "keyData")
		if err != nil {
			return nil, err
		}
		parsed, err := x509.ParsePKCS8PrivateKey(der)
		if err != nil {
			return nil, newDOMErr("DataError", "Invalid PKCS8 X25519 private key.")
		}
		priv, ok := parsed.(*ecdh.PrivateKey)
		if !ok || priv.Curve() != ecdh.X25519() {
			return nil, newDOMErr("DataError", "PKCS8 key is not X25519.")
		}
		return s.buildKeyObject(&cryptoKey{
			keyType:     "private",
			extractable: extractable,
			algName:     "X25519",
			usages:      usages,
			priv:        priv,
		}), nil
	case "jwk":
		jwk, err := parseJWKObject(s.vm, keyDataVal)
		if err != nil {
			return nil, err
		}
		if jwk.kty != "OKP" || jwk.crv != "X25519" {
			return nil, newDOMErr("DataError", "JWK kty/crv must be OKP/X25519.")
		}
		if err := checkJWKCommon(jwk, extractable, usages); err != nil {
			return nil, err
		}
		if jwk.d != "" {
			if err := validateUsages(usages, []string{"deriveKey", "deriveBits"}, false); err != nil {
				return nil, err
			}
			dBytes, err := decodeB64URL(jwk.d)
			if err != nil {
				return nil, newDOMErr("DataError", "Invalid JWK X25519 d.")
			}
			priv, err := ecdh.X25519().NewPrivateKey(dBytes)
			if err != nil {
				return nil, newDOMErr("DataError", "Invalid JWK X25519 private key.")
			}
			return s.buildKeyObject(&cryptoKey{
				keyType:     "private",
				extractable: extractable,
				algName:     "X25519",
				usages:      usages,
				priv:        priv,
			}), nil
		}
		if err := validateUsages(usages, nil, true); err != nil {
			return nil, err
		}
		xBytes, err := decodeB64URL(jwk.x)
		if err != nil {
			return nil, newDOMErr("DataError", "Invalid JWK X25519 x.")
		}
		pub, err := ecdh.X25519().NewPublicKey(xBytes)
		if err != nil {
			return nil, newDOMErr("DataError", "Invalid JWK X25519 public key.")
		}
		return s.buildKeyObject(&cryptoKey{
			keyType:     "public",
			extractable: extractable,
			algName:     "X25519",
			usages:      usages,
			pub:         pub,
		}), nil
	}
	return nil, newDOMErr("NotSupportedError", "Unsupported key format.")
}

func (s *cryptoState) importRSAKey(format string, keyDataVal goja.Value, algName, hashName string, extractable bool, usages []string) (*goja.Object, error) {
	var pubAllowed, privAllowed []string
	if algName == "RSA-OAEP" {
		pubAllowed = []string{"encrypt", "wrapKey"}
		privAllowed = []string{"decrypt", "unwrapKey"}
	} else {
		pubAllowed = []string{"verify"}
		privAllowed = []string{"sign"}
	}

	switch format {
	case "spki":
		if err := validateUsages(usages, pubAllowed, true); err != nil {
			return nil, err
		}
		der, err := extractBufferSource(s.vm, keyDataVal, "keyData")
		if err != nil {
			return nil, err
		}
		parsed, err := x509.ParsePKIXPublicKey(der)
		if err != nil {
			return nil, newDOMErr("DataError", "Invalid SPKI RSA public key.")
		}
		pub, ok := parsed.(*rsa.PublicKey)
		if !ok {
			return nil, newDOMErr("DataError", "SPKI key is not RSA.")
		}
		return s.buildKeyObject(&cryptoKey{
			keyType:        "public",
			extractable:    extractable,
			algName:        algName,
			hashName:       hashName,
			modulusLength:  pub.N.BitLen(),
			publicExponent: big.NewInt(int64(pub.E)).Bytes(),
			usages:         usages,
			pub:            pub,
		}), nil
	case "pkcs8":
		if err := validateUsages(usages, privAllowed, false); err != nil {
			return nil, err
		}
		der, err := extractBufferSource(s.vm, keyDataVal, "keyData")
		if err != nil {
			return nil, err
		}
		parsed, err := x509.ParsePKCS8PrivateKey(der)
		if err != nil {
			return nil, newDOMErr("DataError", "Invalid PKCS8 RSA private key.")
		}
		priv, ok := parsed.(*rsa.PrivateKey)
		if !ok {
			return nil, newDOMErr("DataError", "PKCS8 key is not RSA.")
		}
		return s.buildKeyObject(&cryptoKey{
			keyType:        "private",
			extractable:    extractable,
			algName:        algName,
			hashName:       hashName,
			modulusLength:  priv.N.BitLen(),
			publicExponent: big.NewInt(int64(priv.E)).Bytes(),
			usages:         usages,
			priv:           priv,
		}), nil
	case "jwk":
		jwk, err := parseJWKObject(s.vm, keyDataVal)
		if err != nil {
			return nil, err
		}
		if jwk.kty != "RSA" {
			return nil, newDOMErr("DataError", "JWK kty must be 'RSA'.")
		}
		if err := checkJWKCommon(jwk, extractable, usages); err != nil {
			return nil, err
		}
		if jwk.alg != "" && jwk.alg != rsaJWKAlg(algName, hashName) {
			return nil, newDOMErr("DataError", fmt.Sprintf("JWK alg %q does not match %s/%s.", jwk.alg, algName, hashName))
		}
		nBytes, err1 := decodeB64URL(jwk.n)
		eBytes, err2 := decodeB64URL(jwk.e)
		if err1 != nil || err2 != nil || len(nBytes) == 0 || len(eBytes) == 0 {
			return nil, newDOMErr("DataError", "Invalid JWK RSA n/e.")
		}
		n := new(big.Int).SetBytes(nBytes)
		e := int(new(big.Int).SetBytes(eBytes).Int64())
		if jwk.d != "" {
			if err := validateUsages(usages, privAllowed, false); err != nil {
				return nil, err
			}
			dBytes, err1 := decodeB64URL(jwk.d)
			pBytes, err2 := decodeB64URL(jwk.p)
			qBytes, err3 := decodeB64URL(jwk.q)
			if err1 != nil || err2 != nil || err3 != nil || len(dBytes) == 0 || len(pBytes) == 0 || len(qBytes) == 0 {
				return nil, newDOMErr("DataError", "Invalid JWK RSA private parameters.")
			}
			priv := &rsa.PrivateKey{
				PublicKey: rsa.PublicKey{N: n, E: e},
				D:         new(big.Int).SetBytes(dBytes),
				Primes:    []*big.Int{new(big.Int).SetBytes(pBytes), new(big.Int).SetBytes(qBytes)},
			}
			if err := priv.Validate(); err != nil {
				return nil, newDOMErr("DataError", "Invalid RSA private key.")
			}
			priv.Precompute()
			return s.buildKeyObject(&cryptoKey{
				keyType:        "private",
				extractable:    extractable,
				algName:        algName,
				hashName:       hashName,
				modulusLength:  n.BitLen(),
				publicExponent: eBytes,
				usages:         usages,
				priv:           priv,
			}), nil
		}
		if err := validateUsages(usages, pubAllowed, true); err != nil {
			return nil, err
		}
		pub := &rsa.PublicKey{N: n, E: e}
		return s.buildKeyObject(&cryptoKey{
			keyType:        "public",
			extractable:    extractable,
			algName:        algName,
			hashName:       hashName,
			modulusLength:  n.BitLen(),
			publicExponent: eBytes,
			usages:         usages,
			pub:            pub,
		}), nil
	default:
		return nil, newDOMErr("NotSupportedError", fmt.Sprintf("Unsupported format %q for RSA.", format))
	}
}

// --- exportKey ---

func (s *cryptoState) subtleExportKey(args []goja.Value) (goja.Value, error) {
	if len(args) < 2 {
		return nil, newTypeErr("Failed to execute 'exportKey' on 'SubtleCrypto': 2 arguments required.")
	}
	format := args[0].String()
	k, err := s.getKey(args[1], "key")
	if err != nil {
		return nil, err
	}
	if !k.extractable {
		return nil, newDOMErr("InvalidAccessError", "key is not extractable.")
	}

	switch format {
	case "raw":
		switch k.algName {
		case "HMAC", "AES-GCM", "AES-CBC", "AES-CTR", "AES-KW":
			cp := make([]byte, len(k.raw))
			copy(cp, k.raw)
			return s.vm.ToValue(s.vm.NewArrayBuffer(cp)), nil
		case "ECDSA", "ECDH":
			if k.keyType != "public" {
				return nil, newDOMErr("InvalidAccessError", "Only public EC keys can be exported as 'raw'.")
			}
			raw, err := exportECPublicRaw(k)
			if err != nil {
				return nil, err
			}
			return s.vm.ToValue(s.vm.NewArrayBuffer(raw)), nil
		case "Ed25519":
			if k.keyType != "public" {
				return nil, newDOMErr("InvalidAccessError", "Only public Ed25519 keys can be exported as 'raw'.")
			}
			pub := k.pub.(ed25519.PublicKey)
			cp := make([]byte, len(pub))
			copy(cp, pub)
			return s.vm.ToValue(s.vm.NewArrayBuffer(cp)), nil
		case "X25519":
			if k.keyType != "public" {
				return nil, newDOMErr("InvalidAccessError", "Only public X25519 keys can be exported as 'raw'.")
			}
			pub := k.pub.(*ecdh.PublicKey)
			return s.vm.ToValue(s.vm.NewArrayBuffer(pub.Bytes())), nil
		default:
			return nil, newDOMErr("NotSupportedError", fmt.Sprintf("Cannot export %s key in 'raw' format.", k.algName))
		}

	case "spki":
		if k.keyType != "public" {
			return nil, newDOMErr("InvalidAccessError", "Only public keys can be exported as 'spki'.")
		}
		der, err := x509.MarshalPKIXPublicKey(k.pub)
		if err != nil {
			return nil, newDOMErr("OperationError", err.Error())
		}
		return s.vm.ToValue(s.vm.NewArrayBuffer(der)), nil

	case "pkcs8":
		if k.keyType != "private" {
			return nil, newDOMErr("InvalidAccessError", "Only private keys can be exported as 'pkcs8'.")
		}
		der, err := x509.MarshalPKCS8PrivateKey(k.priv)
		if err != nil {
			return nil, newDOMErr("OperationError", err.Error())
		}
		return s.vm.ToValue(s.vm.NewArrayBuffer(der)), nil

	case "jwk":
		return s.exportJWK(k)

	default:
		return nil, newTypeErr(fmt.Sprintf("Invalid key format %q.", format))
	}
}

func exportECPublicRaw(k *cryptoKey) ([]byte, error) {
	switch p := k.pub.(type) {
	case *ecdh.PublicKey:
		return p.Bytes(), nil
	case *ecdsa.PublicKey:
		coordLen := (p.Curve.Params().BitSize + 7) / 8
		out := make([]byte, 1+2*coordLen)
		out[0] = 0x04
		p.X.FillBytes(out[1 : 1+coordLen])
		p.Y.FillBytes(out[1+coordLen:])
		return out, nil
	default:
		return nil, newDOMErr("OperationError", "Invalid EC public key.")
	}
}

func (s *cryptoState) exportJWK(k *cryptoKey) (goja.Value, error) {
	obj := s.vm.NewObject()
	_ = obj.Set("ext", k.extractable)
	ops := make([]string, len(k.usages))
	copy(ops, k.usages)
	_ = obj.Set("key_ops", ops)

	switch k.algName {
	case "HMAC":
		_ = obj.Set("kty", "oct")
		_ = obj.Set("k", encodeB64URL(k.raw))
		_ = obj.Set("alg", hmacJWKAlg(k.hashName))
	case "AES-GCM", "AES-CBC", "AES-CTR", "AES-KW":
		_ = obj.Set("kty", "oct")
		_ = obj.Set("k", encodeB64URL(k.raw))
		_ = obj.Set("alg", aesJWKAlg(k.algName, k.keyBits))
	case "ECDSA", "ECDH":
		_ = obj.Set("kty", "EC")
		_ = obj.Set("crv", k.namedCurve)
		curve, _ := ellipticCurveByName(k.namedCurve)
		coordLen := (curve.Params().BitSize + 7) / 8
		var xBytes, yBytes, dBytes []byte
		if k.keyType == "public" {
			raw, err := exportECPublicRaw(k)
			if err != nil {
				return nil, err
			}
			xBytes = raw[1 : 1+coordLen]
			yBytes = raw[1+coordLen:]
		} else {
			switch priv := k.priv.(type) {
			case *ecdsa.PrivateKey:
				xBytes = make([]byte, coordLen)
				yBytes = make([]byte, coordLen)
				dBytes = make([]byte, coordLen)
				priv.X.FillBytes(xBytes)
				priv.Y.FillBytes(yBytes)
				priv.D.FillBytes(dBytes)
			case *ecdh.PrivateKey:
				rawPub := priv.PublicKey().Bytes()
				xBytes = rawPub[1 : 1+coordLen]
				yBytes = rawPub[1+coordLen:]
				dBytes = priv.Bytes()
			}
		}
		_ = obj.Set("x", encodeB64URL(xBytes))
		_ = obj.Set("y", encodeB64URL(yBytes))
		if len(dBytes) > 0 {
			_ = obj.Set("d", encodeB64URL(dBytes))
		}
	case "Ed25519":
		_ = obj.Set("kty", "OKP")
		_ = obj.Set("crv", "Ed25519")
		if k.keyType == "public" {
			pub := k.pub.(ed25519.PublicKey)
			_ = obj.Set("x", encodeB64URL(pub))
		} else {
			priv := k.priv.(ed25519.PrivateKey)
			_ = obj.Set("x", encodeB64URL(priv.Public().(ed25519.PublicKey)))
			_ = obj.Set("d", encodeB64URL(priv.Seed()))
		}
	case "X25519":
		_ = obj.Set("kty", "OKP")
		_ = obj.Set("crv", "X25519")
		if k.keyType == "public" {
			pub := k.pub.(*ecdh.PublicKey)
			_ = obj.Set("x", encodeB64URL(pub.Bytes()))
		} else {
			priv := k.priv.(*ecdh.PrivateKey)
			_ = obj.Set("x", encodeB64URL(priv.PublicKey().Bytes()))
			_ = obj.Set("d", encodeB64URL(priv.Bytes()))
		}
	case "RSASSA-PKCS1-v1_5", "RSA-PSS", "RSA-OAEP":
		_ = obj.Set("kty", "RSA")
		_ = obj.Set("alg", rsaJWKAlg(k.algName, k.hashName))
		if k.keyType == "public" {
			pub := k.pub.(*rsa.PublicKey)
			_ = obj.Set("n", encodeB64URL(pub.N.Bytes()))
			_ = obj.Set("e", encodeB64URL(big.NewInt(int64(pub.E)).Bytes()))
		} else {
			priv := k.priv.(*rsa.PrivateKey)
			_ = obj.Set("n", encodeB64URL(priv.N.Bytes()))
			_ = obj.Set("e", encodeB64URL(big.NewInt(int64(priv.E)).Bytes()))
			_ = obj.Set("d", encodeB64URL(priv.D.Bytes()))
			_ = obj.Set("p", encodeB64URL(priv.Primes[0].Bytes()))
			_ = obj.Set("q", encodeB64URL(priv.Primes[1].Bytes()))
			dp := new(big.Int).Mod(priv.D, new(big.Int).Sub(priv.Primes[0], big.NewInt(1)))
			dq := new(big.Int).Mod(priv.D, new(big.Int).Sub(priv.Primes[1], big.NewInt(1)))
			qi := new(big.Int).ModInverse(priv.Primes[1], priv.Primes[0])
			_ = obj.Set("dp", encodeB64URL(dp.Bytes()))
			_ = obj.Set("dq", encodeB64URL(dq.Bytes()))
			if qi != nil {
				_ = obj.Set("qi", encodeB64URL(qi.Bytes()))
			}
		}
	default:
		return nil, newDOMErr("NotSupportedError", fmt.Sprintf("Cannot export %s key as JWK.", k.algName))
	}
	return obj, nil
}

// --- sign / verify ---

func (s *cryptoState) subtleSign(args []goja.Value) (goja.Value, error) {
	if len(args) < 3 {
		return nil, newTypeErr("Failed to execute 'sign' on 'SubtleCrypto': 3 arguments required.")
	}
	algName, algObj, err := parseAlgorithm(s.vm, args[0])
	if err != nil {
		return nil, err
	}
	k, err := s.getKey(args[1], "key")
	if err != nil {
		return nil, err
	}
	if err := requireOpKey(k, algName, "sign"); err != nil {
		return nil, err
	}
	data, err := extractBufferSource(s.vm, args[2], "data")
	if err != nil {
		return nil, err
	}

	var sig []byte
	switch algName {
	case "HMAC":
		hs, err := hashSpecByName(k.hashName)
		if err != nil {
			return nil, err
		}
		mac := hmac.New(hs.newHash, k.raw)
		_, _ = mac.Write(data)
		sig = mac.Sum(nil)

	case "ECDSA":
		if algObj == nil {
			return nil, newTypeErr("ECDSA sign requires an algorithm object with hash.")
		}
		hs, err := parseHashSpec(s.vm, algObj.Get("hash"))
		if err != nil {
			return nil, err
		}
		h := hs.newHash()
		_, _ = h.Write(data)
		digest := h.Sum(nil)
		priv := k.priv.(*ecdsa.PrivateKey)
		r, sv, err := ecdsa.Sign(rand.Reader, priv, digest)
		if err != nil {
			return nil, newDOMErr("OperationError", err.Error())
		}
		coordLen := (priv.Curve.Params().BitSize + 7) / 8
		sig = make([]byte, 2*coordLen)
		r.FillBytes(sig[:coordLen])
		sv.FillBytes(sig[coordLen:])

	case "Ed25519":
		priv := k.priv.(ed25519.PrivateKey)
		sig = ed25519.Sign(priv, data)

	case "RSASSA-PKCS1-v1_5":
		hs, err := hashSpecByName(k.hashName)
		if err != nil {
			return nil, err
		}
		h := hs.newHash()
		_, _ = h.Write(data)
		digest := h.Sum(nil)
		priv := k.priv.(*rsa.PrivateKey)
		sig, err = rsa.SignPKCS1v15(rand.Reader, priv, cryptoHashFromName(hs.name), digest)
		if err != nil {
			return nil, newDOMErr("OperationError", err.Error())
		}

	case "RSA-PSS":
		if algObj == nil {
			return nil, newTypeErr("RSA-PSS sign requires an algorithm object with saltLength.")
		}
		saltVal := algObj.Get("saltLength")
		if saltVal == nil || goja.IsUndefined(saltVal) || goja.IsNull(saltVal) {
			return nil, newTypeErr("RSA-PSS saltLength is required.")
		}
		saltLen := int(saltVal.ToInteger())
		if saltLen < 0 {
			return nil, newDOMErr("OperationError", "saltLength must be non-negative.")
		}
		hs, err := hashSpecByName(k.hashName)
		if err != nil {
			return nil, err
		}
		h := hs.newHash()
		_, _ = h.Write(data)
		digest := h.Sum(nil)
		priv := k.priv.(*rsa.PrivateKey)
		sig, err = rsa.SignPSS(rand.Reader, priv, cryptoHashFromName(hs.name), digest, &rsa.PSSOptions{SaltLength: saltLen})
		if err != nil {
			return nil, newDOMErr("OperationError", err.Error())
		}

	default:
		return nil, newDOMErr("NotSupportedError", fmt.Sprintf("Unrecognized algorithm name: %s", algName))
	}

	return s.vm.ToValue(s.vm.NewArrayBuffer(sig)), nil
}

func (s *cryptoState) subtleVerify(args []goja.Value) (goja.Value, error) {
	if len(args) < 4 {
		return nil, newTypeErr("Failed to execute 'verify' on 'SubtleCrypto': 4 arguments required.")
	}
	algName, algObj, err := parseAlgorithm(s.vm, args[0])
	if err != nil {
		return nil, err
	}
	k, err := s.getKey(args[1], "key")
	if err != nil {
		return nil, err
	}
	if err := requireOpKey(k, algName, "verify"); err != nil {
		return nil, err
	}
	sig, err := extractBufferSource(s.vm, args[2], "signature")
	if err != nil {
		return nil, err
	}
	data, err := extractBufferSource(s.vm, args[3], "data")
	if err != nil {
		return nil, err
	}

	var valid bool
	switch algName {
	case "HMAC":
		hs, err := hashSpecByName(k.hashName)
		if err != nil {
			return nil, err
		}
		mac := hmac.New(hs.newHash, k.raw)
		_, _ = mac.Write(data)
		valid = hmac.Equal(sig, mac.Sum(nil))

	case "ECDSA":
		if algObj == nil {
			return nil, newTypeErr("ECDSA verify requires an algorithm object with hash.")
		}
		hs, err := parseHashSpec(s.vm, algObj.Get("hash"))
		if err != nil {
			return nil, err
		}
		pub := k.pub.(*ecdsa.PublicKey)
		coordLen := (pub.Curve.Params().BitSize + 7) / 8
		if len(sig) == 2*coordLen {
			h := hs.newHash()
			_, _ = h.Write(data)
			digest := h.Sum(nil)
			r := new(big.Int).SetBytes(sig[:coordLen])
			sv := new(big.Int).SetBytes(sig[coordLen:])
			valid = ecdsa.Verify(pub, digest, r, sv)
		}

	case "Ed25519":
		pub := k.pub.(ed25519.PublicKey)
		valid = ed25519.Verify(pub, data, sig)

	case "RSASSA-PKCS1-v1_5":
		hs, err := hashSpecByName(k.hashName)
		if err != nil {
			return nil, err
		}
		h := hs.newHash()
		_, _ = h.Write(data)
		digest := h.Sum(nil)
		pub := k.pub.(*rsa.PublicKey)
		valid = rsa.VerifyPKCS1v15(pub, cryptoHashFromName(hs.name), digest, sig) == nil

	case "RSA-PSS":
		if algObj == nil {
			return nil, newTypeErr("RSA-PSS verify requires an algorithm object with saltLength.")
		}
		saltVal := algObj.Get("saltLength")
		if saltVal == nil || goja.IsUndefined(saltVal) || goja.IsNull(saltVal) {
			return nil, newTypeErr("RSA-PSS saltLength is required.")
		}
		saltLen := int(saltVal.ToInteger())
		if saltLen < 0 {
			return nil, newDOMErr("OperationError", "saltLength must be non-negative.")
		}
		hs, err := hashSpecByName(k.hashName)
		if err != nil {
			return nil, err
		}
		h := hs.newHash()
		_, _ = h.Write(data)
		digest := h.Sum(nil)
		pub := k.pub.(*rsa.PublicKey)
		valid = rsa.VerifyPSS(pub, cryptoHashFromName(hs.name), digest, sig, &rsa.PSSOptions{SaltLength: saltLen}) == nil

	default:
		return nil, newDOMErr("NotSupportedError", fmt.Sprintf("Unrecognized algorithm name: %s", algName))
	}

	return s.vm.ToValue(valid), nil
}

// --- encrypt / decrypt ---

func (s *cryptoState) subtleEncrypt(args []goja.Value) (goja.Value, error) {
	if len(args) < 3 {
		return nil, newTypeErr("Failed to execute 'encrypt' on 'SubtleCrypto': 3 arguments required.")
	}
	algName, algObj, err := parseAlgorithm(s.vm, args[0])
	if err != nil {
		return nil, err
	}
	k, err := s.getKey(args[1], "key")
	if err != nil {
		return nil, err
	}
	if err := requireOpKey(k, algName, "encrypt"); err != nil {
		return nil, err
	}
	data, err := extractBufferSource(s.vm, args[2], "data")
	if err != nil {
		return nil, err
	}
	out, err := s.encryptBytes(algName, algObj, k, data)
	if err != nil {
		return nil, err
	}
	return s.vm.ToValue(s.vm.NewArrayBuffer(out)), nil
}

func (s *cryptoState) subtleDecrypt(args []goja.Value) (goja.Value, error) {
	if len(args) < 3 {
		return nil, newTypeErr("Failed to execute 'decrypt' on 'SubtleCrypto': 3 arguments required.")
	}
	algName, algObj, err := parseAlgorithm(s.vm, args[0])
	if err != nil {
		return nil, err
	}
	k, err := s.getKey(args[1], "key")
	if err != nil {
		return nil, err
	}
	if err := requireOpKey(k, algName, "decrypt"); err != nil {
		return nil, err
	}
	data, err := extractBufferSource(s.vm, args[2], "data")
	if err != nil {
		return nil, err
	}
	out, err := s.decryptBytes(algName, algObj, k, data)
	if err != nil {
		return nil, err
	}
	return s.vm.ToValue(s.vm.NewArrayBuffer(out)), nil
}

func (s *cryptoState) encryptBytes(algName string, algObj *goja.Object, k *cryptoKey, data []byte) ([]byte, error) {
	switch algName {
	case "AES-GCM":
		gcm, iv, aad, err := s.prepareAESGCM(algObj, k)
		if err != nil {
			return nil, err
		}
		return gcm.Seal(nil, iv, data, aad), nil

	case "AES-CBC":
		if algObj == nil {
			return nil, newTypeErr("AES-CBC requires an algorithm object with iv.")
		}
		iv, err := extractBufferSource(s.vm, algObj.Get("iv"), "iv")
		if err != nil {
			return nil, err
		}
		if len(iv) != aes.BlockSize {
			return nil, newDOMErr("OperationError", "AES-CBC iv must be 16 bytes.")
		}
		block, err := aes.NewCipher(k.raw)
		if err != nil {
			return nil, newDOMErr("OperationError", err.Error())
		}
		padded := pkcs7Pad(data, aes.BlockSize)
		out := make([]byte, len(padded))
		cipher.NewCBCEncrypter(block, iv).CryptBlocks(out, padded)
		return out, nil

	case "AES-CTR":
		return s.aesCTRCrypt(algObj, k, data)

	case "AES-KW":
		return aesKWWrap(k.raw, data)

	case "RSA-OAEP":
		var label []byte
		if algObj != nil {
			if lv := algObj.Get("label"); lv != nil && !goja.IsUndefined(lv) && !goja.IsNull(lv) {
				var err error
				label, err = extractBufferSource(s.vm, lv, "label")
				if err != nil {
					return nil, err
				}
			}
		}
		hs, err := hashSpecByName(k.hashName)
		if err != nil {
			return nil, err
		}
		pub := k.pub.(*rsa.PublicKey)
		out, err := rsa.EncryptOAEP(hs.newHash(), rand.Reader, pub, data, label)
		if err != nil {
			return nil, newDOMErr("OperationError", err.Error())
		}
		return out, nil

	default:
		return nil, newDOMErr("NotSupportedError", fmt.Sprintf("Unrecognized algorithm name: %s", algName))
	}
}

func (s *cryptoState) decryptBytes(algName string, algObj *goja.Object, k *cryptoKey, data []byte) ([]byte, error) {
	switch algName {
	case "AES-GCM":
		gcm, iv, aad, err := s.prepareAESGCM(algObj, k)
		if err != nil {
			return nil, err
		}
		out, err := gcm.Open(nil, iv, data, aad)
		if err != nil {
			return nil, newDOMErr("OperationError", "AES-GCM decryption failed.")
		}
		return out, nil

	case "AES-CBC":
		if algObj == nil {
			return nil, newTypeErr("AES-CBC requires an algorithm object with iv.")
		}
		iv, err := extractBufferSource(s.vm, algObj.Get("iv"), "iv")
		if err != nil {
			return nil, err
		}
		if len(iv) != aes.BlockSize {
			return nil, newDOMErr("OperationError", "AES-CBC iv must be 16 bytes.")
		}
		if len(data) == 0 || len(data)%aes.BlockSize != 0 {
			return nil, newDOMErr("OperationError", "AES-CBC ciphertext length must be a non-zero multiple of 16 bytes.")
		}
		block, err := aes.NewCipher(k.raw)
		if err != nil {
			return nil, newDOMErr("OperationError", err.Error())
		}
		out := make([]byte, len(data))
		cipher.NewCBCDecrypter(block, iv).CryptBlocks(out, data)
		unpadded, err := pkcs7Unpad(out, aes.BlockSize)
		if err != nil {
			return nil, newDOMErr("OperationError", "Invalid PKCS7 padding.")
		}
		return unpadded, nil

	case "AES-CTR":
		return s.aesCTRCrypt(algObj, k, data)

	case "AES-KW":
		return aesKWUnwrap(k.raw, data)

	case "RSA-OAEP":
		var label []byte
		if algObj != nil {
			if lv := algObj.Get("label"); lv != nil && !goja.IsUndefined(lv) && !goja.IsNull(lv) {
				var err error
				label, err = extractBufferSource(s.vm, lv, "label")
				if err != nil {
					return nil, err
				}
			}
		}
		hs, err := hashSpecByName(k.hashName)
		if err != nil {
			return nil, err
		}
		priv := k.priv.(*rsa.PrivateKey)
		out, err := rsa.DecryptOAEP(hs.newHash(), rand.Reader, priv, data, label)
		if err != nil {
			return nil, newDOMErr("OperationError", "RSA-OAEP decryption failed.")
		}
		return out, nil

	default:
		return nil, newDOMErr("NotSupportedError", fmt.Sprintf("Unrecognized algorithm name: %s", algName))
	}
}

func (s *cryptoState) prepareAESGCM(algObj *goja.Object, k *cryptoKey) (cipher.AEAD, []byte, []byte, error) {
	if algObj == nil {
		return nil, nil, nil, newTypeErr("AES-GCM requires an algorithm object with iv.")
	}
	iv, err := extractBufferSource(s.vm, algObj.Get("iv"), "iv")
	if err != nil {
		return nil, nil, nil, err
	}
	if len(iv) == 0 {
		return nil, nil, nil, newDOMErr("OperationError", "AES-GCM iv must not be empty.")
	}
	var aad []byte
	if aadVal := algObj.Get("additionalData"); aadVal != nil && !goja.IsUndefined(aadVal) && !goja.IsNull(aadVal) {
		aad, err = extractBufferSource(s.vm, aadVal, "additionalData")
		if err != nil {
			return nil, nil, nil, err
		}
	}
	tagLenBits := 128
	if tlVal := algObj.Get("tagLength"); tlVal != nil && !goja.IsUndefined(tlVal) && !goja.IsNull(tlVal) {
		tagLenBits = int(tlVal.ToInteger())
	}
	switch tagLenBits {
	case 96, 104, 112, 120, 128:
	case 32, 64:
		return nil, nil, nil, newDOMErr("NotSupportedError", fmt.Sprintf("AES-GCM tagLength %d is not supported.", tagLenBits))
	default:
		return nil, nil, nil, newDOMErr("OperationError", fmt.Sprintf("Invalid AES-GCM tagLength: %d.", tagLenBits))
	}
	block, err := aes.NewCipher(k.raw)
	if err != nil {
		return nil, nil, nil, newDOMErr("OperationError", err.Error())
	}
	var gcm cipher.AEAD
	if len(iv) == 12 && tagLenBits == 128 {
		gcm, err = cipher.NewGCM(block)
	} else if tagLenBits == 128 {
		gcm, err = cipher.NewGCMWithNonceSize(block, len(iv))
	} else if len(iv) == 12 {
		gcm, err = cipher.NewGCMWithTagSize(block, tagLenBits/8)
	} else {
		return nil, nil, nil, newDOMErr("NotSupportedError", "Custom AES-GCM tagLength with non-12-byte IV is not supported.")
	}
	if err != nil {
		return nil, nil, nil, newDOMErr("OperationError", err.Error())
	}
	return gcm, iv, aad, nil
}

func (s *cryptoState) aesCTRCrypt(algObj *goja.Object, k *cryptoKey, data []byte) ([]byte, error) {
	if algObj == nil {
		return nil, newTypeErr("AES-CTR requires an algorithm object with counter and length.")
	}
	counter, err := extractBufferSource(s.vm, algObj.Get("counter"), "counter")
	if err != nil {
		return nil, err
	}
	if len(counter) != aes.BlockSize {
		return nil, newDOMErr("OperationError", "AES-CTR counter must be 16 bytes.")
	}
	lenVal := algObj.Get("length")
	if lenVal == nil || goja.IsUndefined(lenVal) || goja.IsNull(lenVal) {
		return nil, newTypeErr("AES-CTR length is required.")
	}
	ctrBits := int(lenVal.ToInteger())
	if ctrBits < 1 || ctrBits > 128 {
		return nil, newDOMErr("OperationError", "AES-CTR length must be between 1 and 128.")
	}
	numBlocks := (len(data) + aes.BlockSize - 1) / aes.BlockSize
	if ctrBits < 64 && uint64(numBlocks) > (uint64(1)<<ctrBits) {
		return nil, newDOMErr("OperationError", "AES-CTR counter wrapped around.")
	}

	block, err := aes.NewCipher(k.raw)
	if err != nil {
		return nil, newDOMErr("OperationError", err.Error())
	}
	out := make([]byte, len(data))
	ctr := make([]byte, aes.BlockSize)
	copy(ctr, counter)
	keystream := make([]byte, aes.BlockSize)

	for offset := 0; offset < len(data); offset += aes.BlockSize {
		block.Encrypt(keystream, ctr)
		n := min(aes.BlockSize, len(data)-offset)
		for i := 0; i < n; i++ {
			out[offset+i] = data[offset+i] ^ keystream[i]
		}
		incrementCounterBits(ctr, ctrBits)
	}
	return out, nil
}

func incrementCounterBits(ctr []byte, bits int) {
	rem := bits
	for i := len(ctr) - 1; i >= 0 && rem > 0; i-- {
		if rem >= 8 {
			ctr[i]++
			rem -= 8
			if ctr[i] != 0 {
				return
			}
		} else {
			mask := byte((1 << rem) - 1)
			low := (ctr[i] + 1) & mask
			ctr[i] = (ctr[i] &^ mask) | low
			return
		}
	}
}

// --- deriveBits / deriveKey ---

func (s *cryptoState) subtleDeriveBits(args []goja.Value) (goja.Value, error) {
	if len(args) < 2 {
		return nil, newTypeErr("Failed to execute 'deriveBits' on 'SubtleCrypto': at least 2 arguments required.")
	}
	algName, algObj, err := parseAlgorithm(s.vm, args[0])
	if err != nil {
		return nil, err
	}
	k, err := s.getKey(args[1], "baseKey")
	if err != nil {
		return nil, err
	}
	if err := requireOpKey(k, algName, "deriveBits"); err != nil {
		return nil, err
	}
	var lengthPtr *int
	if len(args) >= 3 && !goja.IsUndefined(args[2]) && !goja.IsNull(args[2]) {
		l := int(args[2].ToInteger())
		lengthPtr = &l
	}
	bits, err := s.deriveRawBits(algName, algObj, k, lengthPtr)
	if err != nil {
		return nil, err
	}
	return s.vm.ToValue(s.vm.NewArrayBuffer(bits)), nil
}

func (s *cryptoState) subtleDeriveKey(args []goja.Value) (goja.Value, error) {
	if len(args) < 5 {
		return nil, newTypeErr("Failed to execute 'deriveKey' on 'SubtleCrypto': 5 arguments required.")
	}
	algName, algObj, err := parseAlgorithm(s.vm, args[0])
	if err != nil {
		return nil, err
	}
	k, err := s.getKey(args[1], "baseKey")
	if err != nil {
		return nil, err
	}
	if err := requireOpKey(k, algName, "deriveKey"); err != nil {
		return nil, err
	}
	derivedAlgName, derivedAlgObj, err := parseAlgorithm(s.vm, args[2])
	if err != nil {
		return nil, err
	}
	extractable := args[3].ToBoolean()
	if _, err := parseUsages(s.vm, args[4]); err != nil {
		return nil, err
	}

	// Determine required derived key bit length.
	var lengthBits int
	switch derivedAlgName {
	case "AES-GCM", "AES-CBC", "AES-CTR", "AES-KW":
		if derivedAlgObj == nil {
			return nil, newTypeErr(derivedAlgName + " requires length.")
		}
		lenVal := derivedAlgObj.Get("length")
		if lenVal == nil || goja.IsUndefined(lenVal) || goja.IsNull(lenVal) {
			return nil, newTypeErr("AES length is required.")
		}
		lengthBits = int(lenVal.ToInteger())
		if lengthBits != 128 && lengthBits != 192 && lengthBits != 256 {
			return nil, newDOMErr("OperationError", "AES key length must be 128, 192, or 256 bits.")
		}
	case "HMAC":
		if derivedAlgObj == nil {
			return nil, newTypeErr("HMAC requires hash.")
		}
		hs, err := parseHashSpec(s.vm, derivedAlgObj.Get("hash"))
		if err != nil {
			return nil, err
		}
		lengthBits = hs.blockLen * 8
		if lenVal := derivedAlgObj.Get("length"); lenVal != nil && !goja.IsUndefined(lenVal) && !goja.IsNull(lenVal) {
			lengthBits = int(lenVal.ToInteger())
		}
		if lengthBits <= 0 {
			return nil, newDOMErr("OperationError", "HMAC length must be positive.")
		}
	default:
		return nil, newDOMErr("NotSupportedError", fmt.Sprintf("Cannot derive key for algorithm %q.", derivedAlgName))
	}

	raw, err := s.deriveRawBits(algName, algObj, k, &lengthBits)
	if err != nil {
		return nil, err
	}
	return s.subtleImportKey([]goja.Value{
		s.vm.ToValue("raw"),
		s.vm.ToValue(s.vm.NewArrayBuffer(raw)),
		args[2],
		s.vm.ToValue(extractable),
		args[4],
	})
}

func (s *cryptoState) deriveRawBits(algName string, algObj *goja.Object, k *cryptoKey, lengthPtr *int) ([]byte, error) {
	switch algName {
	case "PBKDF2":
		if lengthPtr == nil {
			return nil, newTypeErr("PBKDF2 deriveBits requires length.")
		}
		length := *lengthPtr
		if length < 0 || length%8 != 0 {
			return nil, newDOMErr("OperationError", "PBKDF2 length must be a non-negative multiple of 8.")
		}
		if algObj == nil {
			return nil, newTypeErr("PBKDF2 requires an algorithm object.")
		}
		salt, err := extractBufferSource(s.vm, algObj.Get("salt"), "salt")
		if err != nil {
			return nil, err
		}
		iterVal := algObj.Get("iterations")
		if iterVal == nil || goja.IsUndefined(iterVal) || goja.IsNull(iterVal) {
			return nil, newTypeErr("PBKDF2 iterations is required.")
		}
		iterations := int(iterVal.ToInteger())
		if iterations < 1 {
			return nil, newDOMErr("OperationError", "PBKDF2 iterations must be >= 1.")
		}
		hs, err := parseHashSpec(s.vm, algObj.Get("hash"))
		if err != nil {
			return nil, err
		}
		if length == 0 {
			return []byte{}, nil
		}
		return pbkdf2.Key(k.raw, salt, iterations, length/8, hs.newHash), nil

	case "HKDF":
		if lengthPtr == nil {
			return nil, newTypeErr("HKDF deriveBits requires length.")
		}
		length := *lengthPtr
		if length < 0 || length%8 != 0 {
			return nil, newDOMErr("OperationError", "HKDF length must be a non-negative multiple of 8.")
		}
		if algObj == nil {
			return nil, newTypeErr("HKDF requires an algorithm object.")
		}
		hs, err := parseHashSpec(s.vm, algObj.Get("hash"))
		if err != nil {
			return nil, err
		}
		salt, err := extractBufferSource(s.vm, algObj.Get("salt"), "salt")
		if err != nil {
			return nil, err
		}
		info, err := extractBufferSource(s.vm, algObj.Get("info"), "info")
		if err != nil {
			return nil, err
		}
		if length == 0 {
			return []byte{}, nil
		}
		nBytes := length / 8
		if nBytes > 255*hs.size {
			return nil, newDOMErr("OperationError", "HKDF requested length exceeds maximum.")
		}
		r := hkdf.New(hs.newHash, k.raw, salt, info)
		out := make([]byte, nBytes)
		if _, err := r.Read(out); err != nil {
			return nil, newDOMErr("OperationError", err.Error())
		}
		return out, nil

	case "ECDH", "X25519":
		if algObj == nil {
			return nil, newTypeErr(algName + " requires an algorithm object with public.")
		}
		pubKey, err := s.getKey(algObj.Get("public"), "public")
		if err != nil {
			return nil, err
		}
		if pubKey.algName != algName || pubKey.keyType != "public" {
			return nil, newDOMErr("InvalidAccessError", "Invalid public key for "+algName+".")
		}
		if algName == "ECDH" && pubKey.namedCurve != k.namedCurve {
			return nil, newDOMErr("InvalidAccessError", "ECDH curve mismatch.")
		}
		priv := k.priv.(*ecdh.PrivateKey)
		pub := pubKey.pub.(*ecdh.PublicKey)
		secret, err := priv.ECDH(pub)
		if err != nil {
			return nil, newDOMErr("OperationError", err.Error())
		}
		if lengthPtr == nil {
			return secret, nil
		}
		length := *lengthPtr
		if length < 0 || length > len(secret)*8 {
			return nil, newDOMErr("OperationError", "Requested ECDH length exceeds shared secret size.")
		}
		if length == 0 {
			return []byte{}, nil
		}
		nBytes := (length + 7) / 8
		out := make([]byte, nBytes)
		copy(out, secret[:nBytes])
		if rem := length % 8; rem != 0 {
			out[nBytes-1] &= byte(0xff << (8 - rem))
		}
		return out, nil

	default:
		return nil, newDOMErr("NotSupportedError", fmt.Sprintf("Unrecognized algorithm name: %s", algName))
	}
}

// --- wrapKey / unwrapKey ---

func (s *cryptoState) subtleWrapKey(args []goja.Value) (goja.Value, error) {
	if len(args) < 4 {
		return nil, newTypeErr("Failed to execute 'wrapKey' on 'SubtleCrypto': 4 arguments required.")
	}
	format := args[0].String()
	keyToWrap, err := s.getKey(args[1], "key")
	if err != nil {
		return nil, err
	}
	if !keyToWrap.extractable {
		return nil, newDOMErr("InvalidAccessError", "key is not extractable.")
	}
	wrapKey, err := s.getKey(args[2], "wrappingKey")
	if err != nil {
		return nil, err
	}
	algName, algObj, err := parseAlgorithm(s.vm, args[3])
	if err != nil {
		return nil, err
	}
	if err := requireOpKey(wrapKey, algName, "wrapKey"); err != nil {
		return nil, err
	}

	exportedVal, err := s.subtleExportKey([]goja.Value{args[0], args[1]})
	if err != nil {
		return nil, err
	}
	var plaintext []byte
	if format == "jwk" {
		jsonStr, err := s.vm.RunString("JSON.stringify")
		if err == nil {
			if fn, ok := goja.AssertFunction(jsonStr); ok {
				res, err := fn(goja.Undefined(), exportedVal)
				if err == nil {
					plaintext = []byte(res.String())
				}
			}
		}
		if plaintext == nil {
			return nil, newDOMErr("OperationError", "Failed to serialize JWK.")
		}
	} else {
		plaintext, err = extractBufferSource(s.vm, exportedVal, "exportedKey")
		if err != nil {
			return nil, err
		}
	}
	wrapped, err := s.encryptBytes(algName, algObj, wrapKey, plaintext)
	if err != nil {
		return nil, err
	}
	return s.vm.ToValue(s.vm.NewArrayBuffer(wrapped)), nil
}

func (s *cryptoState) subtleUnwrapKey(args []goja.Value) (goja.Value, error) {
	if len(args) < 7 {
		return nil, newTypeErr("Failed to execute 'unwrapKey' on 'SubtleCrypto': 7 arguments required.")
	}
	format := args[0].String()
	wrappedBytes, err := extractBufferSource(s.vm, args[1], "wrappedKey")
	if err != nil {
		return nil, err
	}
	unwrapKey, err := s.getKey(args[2], "unwrappingKey")
	if err != nil {
		return nil, err
	}
	algName, algObj, err := parseAlgorithm(s.vm, args[3])
	if err != nil {
		return nil, err
	}
	if err := requireOpKey(unwrapKey, algName, "unwrapKey"); err != nil {
		return nil, err
	}

	plaintext, err := s.decryptBytes(algName, algObj, unwrapKey, wrappedBytes)
	if err != nil {
		return nil, err
	}

	var keyDataVal goja.Value
	if format == "jwk" {
		jsonParse, err := s.vm.RunString("JSON.parse")
		if err != nil {
			return nil, newDOMErr("DataError", "Failed to parse JWK.")
		}
		fn, ok := goja.AssertFunction(jsonParse)
		if !ok {
			return nil, newDOMErr("DataError", "Failed to parse JWK.")
		}
		parsed, err := fn(goja.Undefined(), s.vm.ToValue(string(plaintext)))
		if err != nil {
			return nil, newDOMErr("DataError", "Invalid unwrapped JWK JSON.")
		}
		keyDataVal = parsed
	} else {
		keyDataVal = s.vm.ToValue(s.vm.NewArrayBuffer(plaintext))
	}
	return s.subtleImportKey([]goja.Value{
		args[0],
		keyDataVal,
		args[4],
		args[5],
		args[6],
	})
}

// --- Helpers ---

func ellipticCurveByName(name string) (elliptic.Curve, error) {
	switch name {
	case "P-256":
		return elliptic.P256(), nil
	case "P-384":
		return elliptic.P384(), nil
	case "P-521":
		return elliptic.P521(), nil
	default:
		return nil, newDOMErr("NotSupportedError", fmt.Sprintf("Unsupported namedCurve: %s", name))
	}
}

func ecdhCurveByName(name string) (ecdh.Curve, error) {
	switch name {
	case "P-256":
		return ecdh.P256(), nil
	case "P-384":
		return ecdh.P384(), nil
	case "P-521":
		return ecdh.P521(), nil
	default:
		return nil, newDOMErr("NotSupportedError", fmt.Sprintf("Unsupported namedCurve: %s", name))
	}
}

func cryptoHashFromName(name string) crypto.Hash {
	switch name {
	case "SHA-1":
		return crypto.SHA1
	case "SHA-256":
		return crypto.SHA256
	case "SHA-384":
		return crypto.SHA384
	case "SHA-512":
		return crypto.SHA512
	default:
		return 0
	}
}

func pkcs7Pad(data []byte, blockSize int) []byte {
	padLen := blockSize - (len(data) % blockSize)
	out := make([]byte, len(data)+padLen)
	copy(out, data)
	for i := len(data); i < len(out); i++ {
		out[i] = byte(padLen)
	}
	return out
}

func pkcs7Unpad(data []byte, blockSize int) ([]byte, error) {
	if len(data) == 0 || len(data)%blockSize != 0 {
		return nil, errors.New("invalid block size")
	}
	padLen := int(data[len(data)-1])
	if padLen == 0 || padLen > blockSize || padLen > len(data) {
		return nil, errors.New("invalid padding")
	}
	for i := len(data) - padLen; i < len(data); i++ {
		if int(data[i]) != padLen {
			return nil, errors.New("invalid padding")
		}
	}
	return data[:len(data)-padLen], nil
}

// aesKWWrap implements RFC 3394 AES Key Wrap.
func aesKWWrap(kek, plaintext []byte) ([]byte, error) {
	if len(plaintext) < 16 || len(plaintext)%8 != 0 {
		return nil, newDOMErr("OperationError", "AES-KW plaintext length must be a multiple of 8 bytes and >= 16 bytes.")
	}
	block, err := aes.NewCipher(kek)
	if err != nil {
		return nil, newDOMErr("OperationError", err.Error())
	}
	n := len(plaintext) / 8
	r := make([][]byte, n)
	for i := 0; i < n; i++ {
		r[i] = make([]byte, 8)
		copy(r[i], plaintext[i*8:(i+1)*8])
	}
	a := []byte{0xA6, 0xA6, 0xA6, 0xA6, 0xA6, 0xA6, 0xA6, 0xA6}
	buf := make([]byte, 16)
	for j := 0; j < 6; j++ {
		for i := 0; i < n; i++ {
			copy(buf[:8], a)
			copy(buf[8:], r[i])
			block.Encrypt(buf, buf)
			t := uint64(n*j + i + 1)
			val := binary.BigEndian.Uint64(buf[:8]) ^ t
			binary.BigEndian.PutUint64(a, val)
			copy(r[i], buf[8:])
		}
	}
	out := make([]byte, 8*(n+1))
	copy(out[:8], a)
	for i := 0; i < n; i++ {
		copy(out[(i+1)*8:], r[i])
	}
	return out, nil
}

// aesKWUnwrap implements RFC 3394 AES Key Unwrap.
func aesKWUnwrap(kek, ciphertext []byte) ([]byte, error) {
	if len(ciphertext) < 24 || len(ciphertext)%8 != 0 {
		return nil, newDOMErr("OperationError", "AES-KW ciphertext length must be a multiple of 8 bytes and >= 24 bytes.")
	}
	block, err := aes.NewCipher(kek)
	if err != nil {
		return nil, newDOMErr("OperationError", err.Error())
	}
	n := len(ciphertext)/8 - 1
	a := make([]byte, 8)
	copy(a, ciphertext[:8])
	r := make([][]byte, n)
	for i := 0; i < n; i++ {
		r[i] = make([]byte, 8)
		copy(r[i], ciphertext[(i+1)*8:(i+2)*8])
	}
	buf := make([]byte, 16)
	for j := 5; j >= 0; j-- {
		for i := n - 1; i >= 0; i-- {
			t := uint64(n*j + i + 1)
			val := binary.BigEndian.Uint64(a) ^ t
			binary.BigEndian.PutUint64(buf[:8], val)
			copy(buf[8:], r[i])
			block.Decrypt(buf, buf)
			copy(a, buf[:8])
			copy(r[i], buf[8:])
		}
	}
	expectedIV := []byte{0xA6, 0xA6, 0xA6, 0xA6, 0xA6, 0xA6, 0xA6, 0xA6}
	if !bytes.Equal(a, expectedIV) {
		return nil, newDOMErr("OperationError", "AES-KW integrity check failed.")
	}
	out := make([]byte, 8*n)
	for i := 0; i < n; i++ {
		copy(out[i*8:], r[i])
	}
	return out, nil
}

type jwkData struct {
	kty    string
	alg    string
	use    string
	crv    string
	k      string
	x      string
	y      string
	d      string
	n      string
	e      string
	p      string
	q      string
	hasExt bool
	ext    bool
	keyOps []string
	hasOps bool
}

func parseJWKObject(vm *goja.Runtime, v goja.Value) (jwkData, error) {
	if v == nil || goja.IsUndefined(v) || goja.IsNull(v) {
		return jwkData{}, newTypeErr("JWK keyData must be an object.")
	}
	obj, ok := v.(*goja.Object)
	if !ok {
		return jwkData{}, newTypeErr("JWK keyData must be an object.")
	}
	strField := func(name string) string {
		fv := obj.Get(name)
		if fv == nil || goja.IsUndefined(fv) || goja.IsNull(fv) {
			return ""
		}
		return fv.String()
	}
	j := jwkData{
		kty: strField("kty"),
		alg: strField("alg"),
		use: strField("use"),
		crv: strField("crv"),
		k:   strField("k"),
		x:   strField("x"),
		y:   strField("y"),
		d:   strField("d"),
		n:   strField("n"),
		e:   strField("e"),
		p:   strField("p"),
		q:   strField("q"),
	}
	if extVal := obj.Get("ext"); extVal != nil && !goja.IsUndefined(extVal) && !goja.IsNull(extVal) {
		j.hasExt = true
		j.ext = extVal.ToBoolean()
	}
	if opsVal := obj.Get("key_ops"); opsVal != nil && !goja.IsUndefined(opsVal) && !goja.IsNull(opsVal) {
		j.hasOps = true
		ops, err := parseUsages(vm, opsVal)
		if err != nil {
			return jwkData{}, newDOMErr("DataError", "Invalid JWK key_ops.")
		}
		j.keyOps = ops
	}
	return j, nil
}

func checkJWKCommon(j jwkData, extractable bool, usages []string) error {
	if j.hasExt && !j.ext && extractable {
		return newDOMErr("DataError", "JWK ext is false, cannot import as extractable.")
	}
	if j.hasOps {
		for _, u := range usages {
			if !slices.Contains(j.keyOps, u) {
				return newDOMErr("DataError", fmt.Sprintf("Requested usage %q is not present in JWK key_ops.", u))
			}
		}
	}
	if j.use != "" {
		switch j.use {
		case "sig":
			for _, u := range usages {
				if u != "sign" && u != "verify" {
					return newDOMErr("DataError", "JWK use 'sig' is incompatible with requested usages.")
				}
			}
		case "enc":
			for _, u := range usages {
				if u != "encrypt" && u != "decrypt" && u != "wrapKey" && u != "unwrapKey" {
					return newDOMErr("DataError", "JWK use 'enc' is incompatible with requested usages.")
				}
			}
		default:
			return newDOMErr("DataError", fmt.Sprintf("Invalid JWK use %q.", j.use))
		}
	}
	return nil
}

func encodeB64URL(b []byte) string {
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeB64URL(s string) ([]byte, error) {
	if s == "" {
		return nil, errors.New("empty base64url")
	}
	return base64.RawURLEncoding.DecodeString(s)
}

func hmacJWKAlg(hashName string) string {
	switch hashName {
	case "SHA-1":
		return "HS1"
	case "SHA-256":
		return "HS256"
	case "SHA-384":
		return "HS384"
	case "SHA-512":
		return "HS512"
	default:
		return ""
	}
}

func aesJWKAlg(algName string, bits int) string {
	switch algName {
	case "AES-GCM":
		return fmt.Sprintf("A%dGCM", bits)
	case "AES-CBC":
		return fmt.Sprintf("A%dCBC", bits)
	case "AES-CTR":
		return fmt.Sprintf("A%dCTR", bits)
	case "AES-KW":
		return fmt.Sprintf("A%dKW", bits)
	default:
		return ""
	}
}

func rsaJWKAlg(algName, hashName string) string {
	suffix := strings.TrimPrefix(hashName, "SHA-")
	switch algName {
	case "RSASSA-PKCS1-v1_5":
		return "RS" + suffix
	case "RSA-PSS":
		return "PS" + suffix
	case "RSA-OAEP":
		if suffix == "1" {
			return "RSA-OAEP"
		}
		return "RSA-OAEP-" + suffix
	default:
		return ""
	}
}
