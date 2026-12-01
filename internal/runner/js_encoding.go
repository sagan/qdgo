package runner

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/dop251/goja"
)

func installEncodingGlobals(vm *goja.Runtime) {
	// TextEncoder
	_ = vm.Set("TextEncoder", func(call goja.ConstructorCall) *goja.Object {
		obj := call.This
		_ = obj.Set("encoding", "utf-8")

		_ = obj.Set("encode", func(fcall goja.FunctionCall) goja.Value {
			s := ""
			if len(fcall.Arguments) > 0 && !goja.IsUndefined(fcall.Arguments[0]) {
				s = fcall.Arguments[0].String()
			}
			s = strings.ToValidUTF8(s, "\uFFFD")
			u8Ctor, _ := goja.AssertConstructor(vm.Get("Uint8Array"))
			ab := vm.NewArrayBuffer([]byte(s))
			if u8Ctor != nil {
				if u8, err := u8Ctor(nil, vm.ToValue(ab)); err == nil {
					return u8
				}
			}
			return vm.ToValue(ab)
		})

		_ = obj.Set("encodeInto", func(fcall goja.FunctionCall) goja.Value {
			if len(fcall.Arguments) < 2 {
				panic(vm.NewTypeError("Failed to execute 'encodeInto' on 'TextEncoder': 2 arguments required."))
			}
			s := ""
			if !goja.IsUndefined(fcall.Arguments[0]) {
				s = fcall.Arguments[0].String()
			}
			s = strings.ToValidUTF8(s, "\uFFFD")

			dest := fcall.Arguments[1]
			if !isArrayBufferView(vm, dest) {
				panic(vm.NewTypeError("Failed to execute 'encodeInto' on 'TextEncoder': parameter 2 is not of type 'Uint8Array'."))
			}
			destObj := dest.ToObject(vm)
			ctorVal := destObj.Get("constructor")
			ctorName := ""
			if ctorVal != nil && !goja.IsUndefined(ctorVal) && !goja.IsNull(ctorVal) {
				if nameVal := ctorVal.ToObject(vm).Get("name"); nameVal != nil && !goja.IsUndefined(nameVal) {
					ctorName = nameVal.String()
				}
			}
			if ctorName != "Uint8Array" {
				panic(vm.NewTypeError("Failed to execute 'encodeInto' on 'TextEncoder': parameter 2 is not of type 'Uint8Array'."))
			}
			ab, ok := destObj.Get("buffer").Export().(goja.ArrayBuffer)
			if !ok || ab.Detached() {
				panic(vm.NewTypeError("Destination Uint8Array buffer is detached or invalid."))
			}
			byteOffset := int(destObj.Get("byteOffset").ToInteger())
			byteLength := int(destObj.Get("byteLength").ToInteger())
			raw := ab.Bytes()
			if byteOffset < 0 || byteLength < 0 || byteOffset+byteLength > len(raw) {
				panic(vm.NewTypeError("Destination Uint8Array bounds out of range."))
			}
			dst := raw[byteOffset : byteOffset+byteLength]

			var readUnits, writtenBytes int
			var buf [utf8.UTFMax]byte
			for _, r := range s {
				n := utf8.EncodeRune(buf[:], r)
				if writtenBytes+n > len(dst) {
					break
				}
				copy(dst[writtenBytes:], buf[:n])
				writtenBytes += n
				if r > 0xFFFF {
					readUnits += 2
				} else {
					readUnits++
				}
			}

			res := vm.NewObject()
			_ = res.Set("read", readUnits)
			_ = res.Set("written", writtenBytes)
			return res
		})

		return nil
	})

	// TextDecoder
	_ = vm.Set("TextDecoder", func(call goja.ConstructorCall) *goja.Object {
		label := "utf-8"
		if len(call.Arguments) > 0 && !goja.IsUndefined(call.Arguments[0]) {
			label = call.Arguments[0].String()
		}
		if !isUTF8Label(label) {
			msg := fmt.Sprintf("Failed to construct 'TextDecoder': The encoding label provided (%q) is invalid.", label)
			if rangeCtor, ok := goja.AssertConstructor(vm.Get("RangeError")); ok {
				if errObj, err := rangeCtor(nil, vm.ToValue(msg)); err == nil {
					panic(errObj)
				}
			}
			panic(vm.NewTypeError("%s", msg))
		}

		fatal := false
		ignoreBOM := false
		if len(call.Arguments) > 1 && !goja.IsUndefined(call.Arguments[1]) && !goja.IsNull(call.Arguments[1]) {
			optObj, ok := call.Arguments[1].(*goja.Object)
			if !ok {
				panic(vm.NewTypeError("Failed to construct 'TextDecoder': parameter 2 is not an object."))
			}
			if fv := optObj.Get("fatal"); fv != nil && !goja.IsUndefined(fv) {
				fatal = fv.ToBoolean()
			}
			if bv := optObj.Get("ignoreBOM"); bv != nil && !goja.IsUndefined(bv) {
				ignoreBOM = bv.ToBoolean()
			}
		}

		obj := call.This
		_ = obj.Set("encoding", "utf-8")
		_ = obj.Set("fatal", fatal)
		_ = obj.Set("ignoreBOM", ignoreBOM)

		_ = obj.Set("decode", func(fcall goja.FunctionCall) goja.Value {
			if len(fcall.Arguments) == 0 || goja.IsUndefined(fcall.Arguments[0]) {
				return vm.ToValue("")
			}
			data, err := extractBufferSource(vm, fcall.Arguments[0], "input")
			if err != nil {
				panic(vm.NewTypeError("%s", err.Error()))
			}
			if !ignoreBOM && len(data) >= 3 && data[0] == 0xEF && data[1] == 0xBB && data[2] == 0xBF {
				data = data[3:]
			}
			if fatal {
				if !utf8.Valid(data) {
					panic(vm.NewTypeError("The encoded data was not valid."))
				}
				return vm.ToValue(string(data))
			}
			return vm.ToValue(decodeUTF8Lossy(data))
		})

		return nil
	})
}

func isUTF8Label(label string) bool {
	switch strings.ToLower(strings.TrimSpace(label)) {
	case "unicode-1-1-utf-8", "unicode11utf8", "unicode20utf8", "utf-8", "utf8", "x-unicode20utf8":
		return true
	default:
		return false
	}
}

func decodeUTF8Lossy(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	var out strings.Builder
	out.Grow(len(b))
	for len(b) > 0 {
		r, size := utf8.DecodeRune(b)
		if r == utf8.RuneError && size == 1 {
			out.WriteRune('\uFFFD')
		} else {
			out.WriteRune(r)
		}
		b = b[size:]
	}
	return out.String()
}
