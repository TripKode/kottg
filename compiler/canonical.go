package compiler

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"reflect"
)

const (
	FunctionHashAlgorithm = "sha256"
	FunctionHashKind      = "canonical-ast-v1"
)

type canonicalPointer struct {
	typeOf reflect.Type
	value  uintptr
}

// CanonicalASTHash fingerprints a declaration without source positions or
// formatting. The v1 encoding includes concrete AST node types and every
// exported field in declaration order.
func CanonicalASTHash(node Node) (string, error) {
	if node == nil {
		return "", fmt.Errorf("cannot hash a nil AST node")
	}
	h := sha256.New()
	if _, err := io.WriteString(h, "kottg:"+FunctionHashKind+"\x00"); err != nil {
		return "", err
	}
	if err := writeCanonicalValue(h, reflect.ValueOf(node), make(map[canonicalPointer]bool)); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func writeCanonicalValue(w io.Writer, value reflect.Value, stack map[canonicalPointer]bool) error {
	if !value.IsValid() {
		return writeCanonicalByte(w, '0')
	}

	switch value.Kind() {
	case reflect.Interface:
		if value.IsNil() {
			return writeCanonicalByte(w, '0')
		}
		if err := writeCanonicalByte(w, 'I'); err != nil {
			return err
		}
		if err := writeCanonicalString(w, canonicalTypeName(value.Elem().Type())); err != nil {
			return err
		}
		return writeCanonicalValue(w, value.Elem(), stack)
	case reflect.Pointer:
		if value.IsNil() {
			return writeCanonicalByte(w, '0')
		}
		key := canonicalPointer{typeOf: value.Type(), value: value.Pointer()}
		if stack[key] {
			return fmt.Errorf("cyclic AST node %s", canonicalTypeName(value.Type()))
		}
		stack[key] = true
		defer delete(stack, key)
		if err := writeCanonicalByte(w, 'P'); err != nil {
			return err
		}
		if err := writeCanonicalString(w, canonicalTypeName(value.Type())); err != nil {
			return err
		}
		return writeCanonicalValue(w, value.Elem(), stack)
	case reflect.Struct:
		if err := writeCanonicalByte(w, 'S'); err != nil {
			return err
		}
		if err := writeCanonicalString(w, canonicalTypeName(value.Type())); err != nil {
			return err
		}
		count := 0
		for i := 0; i < value.NumField(); i++ {
			if value.Type().Field(i).PkgPath == "" {
				count++
			}
		}
		if err := writeCanonicalUint64(w, uint64(count)); err != nil {
			return err
		}
		for i := 0; i < value.NumField(); i++ {
			field := value.Type().Field(i)
			if field.PkgPath != "" {
				continue
			}
			if err := writeCanonicalString(w, field.Name); err != nil {
				return err
			}
			if err := writeCanonicalValue(w, value.Field(i), stack); err != nil {
				return fmt.Errorf("field %s: %w", field.Name, err)
			}
		}
		return nil
	case reflect.Slice, reflect.Array:
		if err := writeCanonicalByte(w, 'L'); err != nil {
			return err
		}
		if err := writeCanonicalString(w, canonicalTypeName(value.Type())); err != nil {
			return err
		}
		if err := writeCanonicalUint64(w, uint64(value.Len())); err != nil {
			return err
		}
		for i := 0; i < value.Len(); i++ {
			if err := writeCanonicalValue(w, value.Index(i), stack); err != nil {
				return err
			}
		}
		return nil
	case reflect.String:
		if err := writeCanonicalByte(w, 's'); err != nil {
			return err
		}
		return writeCanonicalString(w, value.String())
	case reflect.Bool:
		if value.Bool() {
			return writeCanonicalByte(w, '1')
		}
		return writeCanonicalByte(w, '0')
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		if err := writeCanonicalByte(w, 'i'); err != nil {
			return err
		}
		if err := writeCanonicalString(w, canonicalTypeName(value.Type())); err != nil {
			return err
		}
		return writeCanonicalUint64(w, uint64(value.Int()))
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		if err := writeCanonicalByte(w, 'u'); err != nil {
			return err
		}
		if err := writeCanonicalString(w, canonicalTypeName(value.Type())); err != nil {
			return err
		}
		return writeCanonicalUint64(w, value.Uint())
	default:
		return fmt.Errorf("unsupported AST value kind %s (%s)", value.Kind(), canonicalTypeName(value.Type()))
	}
}

func canonicalTypeName(t reflect.Type) string {
	switch t.Kind() {
	case reflect.Pointer:
		return "*" + canonicalTypeName(t.Elem())
	case reflect.Slice:
		return "[]" + canonicalTypeName(t.Elem())
	case reflect.Array:
		return fmt.Sprintf("[%d]%s", t.Len(), canonicalTypeName(t.Elem()))
	}
	if t.Name() != "" && t.PkgPath() != "" {
		return t.PkgPath() + "." + t.Name()
	}
	return t.String()
}

func writeCanonicalByte(w io.Writer, value byte) error {
	_, err := w.Write([]byte{value})
	return err
}

func writeCanonicalUint64(w io.Writer, value uint64) error {
	var encoded [8]byte
	binary.BigEndian.PutUint64(encoded[:], value)
	_, err := w.Write(encoded[:])
	return err
}

func writeCanonicalString(w io.Writer, value string) error {
	if err := writeCanonicalUint64(w, uint64(len(value))); err != nil {
		return err
	}
	_, err := io.WriteString(w, value)
	return err
}
