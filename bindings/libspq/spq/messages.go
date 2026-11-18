package spq

import (
	"bytes"
	"encoding/binary"
	"errors"
	"strings"
)

var errMalformed = errors.New("malformed PostgreSQL message body")

func appendCString(dst []byte, s string) []byte {
	if i := strings.IndexByte(s, 0); i >= 0 {
		s = s[:i]
	}
	return append(append(dst, s...), 0)
}

// AppendQuery appends a Query body, without framing.
func AppendQuery(dst []byte, query string) []byte {
	return appendCString(dst, query)
}

// AppendParse appends a Parse body, without framing.
func AppendParse(dst []byte, stmt, query string, paramTypes []uint32) []byte {
	dst = appendCString(appendCString(dst, stmt), query)
	dst = binary.BigEndian.AppendUint16(dst, uint16(len(paramTypes)))
	for _, oid := range paramTypes {
		dst = binary.BigEndian.AppendUint32(dst, oid)
	}
	return dst
}

// AppendBind appends a Bind body, without framing.
func AppendBind(dst []byte, portal, stmt string, params []Param, resultFormat int) []byte {
	dst = appendCString(appendCString(dst, portal), stmt)
	binaryParams := false
	for _, p := range params {
		if p.Binary {
			binaryParams = true
			break
		}
	}
	if binaryParams {
		dst = binary.BigEndian.AppendUint16(dst, uint16(len(params)))
		for _, p := range params {
			var format uint16
			if p.Binary {
				format = 1
			}
			dst = binary.BigEndian.AppendUint16(dst, format)
		}
	} else {
		dst = binary.BigEndian.AppendUint16(dst, 0)
	}
	dst = binary.BigEndian.AppendUint16(dst, uint16(len(params)))
	for _, p := range params {
		if p.Null {
			dst = binary.BigEndian.AppendUint32(dst, ^uint32(0))
		} else {
			dst = binary.BigEndian.AppendUint32(dst, uint32(len(p.Value)))
			dst = append(dst, p.Value...)
		}
	}
	dst = binary.BigEndian.AppendUint16(dst, 1)
	return binary.BigEndian.AppendUint16(dst, uint16(resultFormat))
}

// AppendDescribe appends a Describe body, without framing.
func AppendDescribe(dst []byte, kind byte, name string) []byte {
	return appendCString(append(dst, kind), name)
}

// AppendExecute appends an Execute body, without framing.
func AppendExecute(dst []byte, portal string, maxRows int32) []byte {
	return binary.BigEndian.AppendUint32(appendCString(dst, portal), uint32(maxRows))
}

// AppendClose appends a Close body, without framing.
func AppendClose(dst []byte, kind byte, name string) []byte {
	return appendCString(append(dst, kind), name)
}

// AppendCopyFail appends a CopyFail body, without framing.
func AppendCopyFail(dst []byte, message string) []byte {
	return appendCString(dst, message)
}

// takeCString returns a body-backed view for immediate conversion by the caller.
func takeCString(body []byte) (value, rest []byte, ok bool) {
	i := bytes.IndexByte(body, 0)
	if i < 0 {
		return nil, nil, false
	}
	return body[:i], body[i+1:], true
}

// DecodeRowDescription decodes an exactly consumed RowDescription body.
func DecodeRowDescription(body []byte) ([]FieldDesc, error) {
	if len(body) < 2 {
		return nil, errMalformed
	}
	n := int(binary.BigEndian.Uint16(body))
	body = body[2:]
	if n > len(body)/19 {
		return nil, errMalformed
	}
	fields := make([]FieldDesc, n)
	for i := range fields {
		name, rest, ok := takeCString(body)
		if !ok || len(rest) < 18 {
			return nil, errMalformed
		}
		fields[i] = FieldDesc{
			Name:     string(name),
			TableOID: binary.BigEndian.Uint32(rest),
			ColumnID: int(int16(binary.BigEndian.Uint16(rest[4:]))),
			TypeOID:  binary.BigEndian.Uint32(rest[6:]),
			TypeSize: int(int16(binary.BigEndian.Uint16(rest[10:]))),
			TypeMod:  int(int32(binary.BigEndian.Uint32(rest[12:]))),
			Format:   int(int16(binary.BigEndian.Uint16(rest[16:]))),
		}
		body = rest[18:]
	}
	if len(body) != 0 {
		return nil, errMalformed
	}
	return fields, nil
}

// CheckDataRow validates field count, lengths and exact body consumption.
func CheckDataRow(body []byte, nfields int) error {
	if len(body) < 2 || int(binary.BigEndian.Uint16(body)) != nfields {
		return errMalformed
	}
	body = body[2:]
	if nfields > len(body)/4 {
		return errMalformed
	}
	for range nfields {
		if len(body) < 4 {
			return errMalformed
		}
		n := int32(binary.BigEndian.Uint32(body))
		body = body[4:]
		if n == -1 {
			continue
		}
		if n < 0 || int64(n) > int64(len(body)) {
			return errMalformed
		}
		body = body[int(n):]
	}
	if len(body) != 0 {
		return errMalformed
	}
	return nil
}

// DecodeString decodes one terminated string and rejects trailing bytes.
func DecodeString(body []byte) (string, error) {
	value, rest, ok := takeCString(body)
	if !ok || len(rest) != 0 {
		return "", errMalformed
	}
	return string(value), nil
}

// DecodeErrorFields decodes error or notice fields in arrival order.
func DecodeErrorFields(body []byte) ([]ErrorField, error) {
	// Count and validate before allocating the owned result.
	rest := body
	n := 0
	for {
		if len(rest) == 0 {
			return nil, errMalformed
		}
		if rest[0] == 0 {
			if len(rest) != 1 {
				return nil, errMalformed
			}
			break
		}
		var ok bool
		_, rest, ok = takeCString(rest[1:])
		if !ok {
			return nil, errMalformed
		}
		n++
	}
	fields := make([]ErrorField, n)
	for i := range fields {
		code := body[0]
		value, rest, _ := takeCString(body[1:])
		fields[i] = ErrorField{Code: code, Value: string(value)}
		body = rest
	}
	return fields, nil
}

// DecodeParameterStatus decodes a name and value with exact consumption.
func DecodeParameterStatus(body []byte) (name, value string, err error) {
	n, rest, ok := takeCString(body)
	if !ok {
		return "", "", errMalformed
	}
	v, rest, ok := takeCString(rest)
	if !ok || len(rest) != 0 {
		return "", "", errMalformed
	}
	return string(n), string(v), nil
}

// DecodeReadyForQuery decodes a single transaction-status byte.
func DecodeReadyForQuery(body []byte) (TransactionStatus, error) {
	if len(body) != 1 {
		return TransUnknown, errMalformed
	}
	switch body[0] {
	case 'I':
		return TransIdle, nil
	case 'T':
		return TransInTrans, nil
	case 'E':
		return TransInError, nil
	default:
		return TransUnknown, nil
	}
}

// DecodeNotification decodes a signed PID, channel and payload.
func DecodeNotification(body []byte) (Notification, error) {
	if len(body) < 4 {
		return Notification{}, errMalformed
	}
	pid := int(int32(binary.BigEndian.Uint32(body)))
	channel, payload, err := DecodeParameterStatus(body[4:])
	if err != nil {
		return Notification{}, err
	}
	return Notification{Channel: channel, BackendPID: pid, Payload: payload}, nil
}

// DecodeParameterDescription decodes an owned slice of parameter type OIDs.
func DecodeParameterDescription(body []byte) ([]uint32, error) {
	if len(body) < 2 {
		return nil, errMalformed
	}
	n := int(binary.BigEndian.Uint16(body))
	body = body[2:]
	if n != len(body)/4 || len(body)%4 != 0 {
		return nil, errMalformed
	}
	types := make([]uint32, n)
	for i := range types {
		types[i] = binary.BigEndian.Uint32(body[i*4:])
	}
	return types, nil
}

// DecodeCopyResponse decodes the overall and per-column formats.
func DecodeCopyResponse(body []byte) (binaryFormat bool, formats []int16, err error) {
	if len(body) < 3 {
		return false, nil, errMalformed
	}
	binaryFormat = body[0] != 0
	n := int(binary.BigEndian.Uint16(body[1:]))
	body = body[3:]
	if n != len(body)/2 || len(body)%2 != 0 {
		return false, nil, errMalformed
	}
	formats = make([]int16, n)
	for i := range formats {
		formats[i] = int16(binary.BigEndian.Uint16(body[i*2:]))
	}
	return binaryFormat, formats, nil
}
