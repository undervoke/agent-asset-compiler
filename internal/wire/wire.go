// Package wire reads and writes protocol buffers by field number, for harness
// files whose schema is not published.
package wire

import (
	"encoding/binary"
	"errors"
)

// Message holds the fields of one message in stored order.
type Message []field

type field struct {
	number int
	varint uint64
	bytes  []byte
}

var errMalformed = errors.New("malformed protocol buffer")

// Parse splits a message into its fields.
func Parse(b []byte) (Message, error) {
	var m Message
	for len(b) > 0 {
		key, n := binary.Uvarint(b)
		if n <= 0 || key>>3 == 0 {
			return nil, errMalformed
		}
		b = b[n:]
		f := field{number: int(key >> 3)}
		size := 0
		switch key & 7 {
		case 0:
			f.varint, size = binary.Uvarint(b)
			if size <= 0 {
				return nil, errMalformed
			}
		case 1:
			size = 8
		case 5:
			size = 4
		case 2:
			length, n := binary.Uvarint(b)
			if n <= 0 || length > uint64(len(b)-n) {
				return nil, errMalformed
			}
			b, size = b[n:], int(length)
		default:
			return nil, errMalformed
		}
		if size > len(b) {
			return nil, errMalformed
		}
		if key&7 != 0 {
			f.bytes = b[:size:size]
		}
		m, b = append(m, f), b[size:]
	}
	return m, nil
}

// All returns the length-delimited or fixed-size values of a field.
func (m Message) All(number int) (list [][]byte) {
	for _, f := range m {
		if f.number == number && f.bytes != nil {
			list = append(list, f.bytes)
		}
	}
	return list
}

// Bytes returns the last value of a field, which is the one that counts.
func (m Message) Bytes(number int) []byte {
	if all := m.All(number); len(all) > 0 {
		return all[len(all)-1]
	}
	return nil
}

func (m Message) String(number int) string { return string(m.Bytes(number)) }

func (m Message) Uint(number int) (v uint64) {
	for _, f := range m {
		if f.number == number {
			v = f.varint
		}
	}
	return v
}

// Has reports whether the message sets a field, also to an empty value.
func (m Message) Has(number int) bool {
	for _, f := range m {
		if f.number == number {
			return true
		}
	}
	return false
}

// Sub returns a nested message, which is empty when it is missing or malformed.
func (m Message) Sub(path ...int) Message {
	for _, number := range path {
		m, _ = Parse(m.Bytes(number))
	}
	return m
}

// Numbers returns the field numbers in stored order.
func (m Message) Numbers() (list []int) {
	for _, f := range m {
		list = append(list, f.number)
	}
	return list
}

// Bytes encodes a length-delimited field from the concatenation of its parts.
func Bytes(number int, parts ...[]byte) []byte {
	size := 0
	for _, p := range parts {
		size += len(p)
	}
	b := binary.AppendUvarint(nil, uint64(number)<<3|2)
	b = binary.AppendUvarint(b, uint64(size))
	for _, p := range parts {
		b = append(b, p...)
	}
	return b
}

func String(number int, s string) []byte { return Bytes(number, []byte(s)) }

func Uint(number int, v uint64) []byte {
	return binary.AppendUvarint(binary.AppendUvarint(nil, uint64(number)<<3), v)
}
