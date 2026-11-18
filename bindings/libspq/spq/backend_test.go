package spq

import "encoding/binary"

func tRowDescription(fields ...FieldDesc) []byte {
	b := binary.BigEndian.AppendUint16(nil, uint16(len(fields)))
	for _, f := range fields {
		b = append(b, f.Name...)
		b = append(b, 0)
		b = binary.BigEndian.AppendUint32(b, f.TableOID)
		b = binary.BigEndian.AppendUint16(b, uint16(f.ColumnID))
		b = binary.BigEndian.AppendUint32(b, f.TypeOID)
		b = binary.BigEndian.AppendUint16(b, uint16(f.TypeSize))
		b = binary.BigEndian.AppendUint32(b, uint32(f.TypeMod))
		b = binary.BigEndian.AppendUint16(b, uint16(f.Format))
	}
	return b
}

func tDataRow(values ...[]byte) []byte {
	b := binary.BigEndian.AppendUint16(nil, uint16(len(values)))
	for _, value := range values {
		if value == nil {
			b = binary.BigEndian.AppendUint32(b, 0xffffffff)
		} else {
			b = binary.BigEndian.AppendUint32(b, uint32(len(value)))
			b = append(b, value...)
		}
	}
	return b
}

func tCommandComplete(tag string) []byte {
	return append([]byte(tag), 0)
}

func tError(fields ...ErrorField) []byte {
	var b []byte
	for _, f := range fields {
		b = append(b, f.Code)
		b = append(b, f.Value...)
		b = append(b, 0)
	}
	return append(b, 0)
}

func tParameterStatus(name, value string) []byte {
	b := append([]byte(name), 0)
	b = append(b, value...)
	return append(b, 0)
}

func tReady(status byte) []byte { return []byte{status} }

func tNotification(pid int32, channel, payload string) []byte {
	b := binary.BigEndian.AppendUint32(nil, uint32(pid))
	b = append(b, channel...)
	b = append(b, 0)
	b = append(b, payload...)
	return append(b, 0)
}

func tParameterDescription(types ...uint32) []byte {
	b := binary.BigEndian.AppendUint16(nil, uint16(len(types)))
	for _, oid := range types {
		b = binary.BigEndian.AppendUint32(b, oid)
	}
	return b
}

func tCopyResponse(binaryFormat bool, formats ...int16) []byte {
	b := []byte{0}
	if binaryFormat {
		b[0] = 1
	}
	b = binary.BigEndian.AppendUint16(b, uint16(len(formats)))
	for _, format := range formats {
		b = binary.BigEndian.AppendUint16(b, uint16(format))
	}
	return b
}
