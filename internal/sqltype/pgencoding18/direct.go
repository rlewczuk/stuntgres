package pgencoding18

// HasPair reports an exact direct default conversion, not reachability.
func HasPair(source, destination int) bool {
	return source >= 0 && source < Count && destination >= 0 && destination < Count && pairs[source][destination]
}

// Dedicated REL_18_0 conversion_procs tables; intentionally includes their
// holes and asymmetric mappings instead of composing through UTF8.
func singleTable(src, dst int) []byte {
	switch [2]int{src, dst} {
	case [2]int{encodingISO88595, encodingKOI8R}:
		return iso2koi[:]
	case [2]int{encodingKOI8R, encodingISO88595}:
		return koi2iso[:]
	case [2]int{encodingWIN1251, encodingKOI8R}:
		return win12512koi[:]
	case [2]int{encodingKOI8R, encodingWIN1251}:
		return koi2win1251[:]
	case [2]int{encodingWIN866, encodingKOI8R}:
		return win8662koi[:]
	case [2]int{encodingKOI8R, encodingWIN866}:
		return koi2win866[:]
	case [2]int{encodingWIN866, encodingWIN1251}:
		return win8662win1251[:]
	case [2]int{encodingWIN1251, encodingWIN866}:
		return win12512win866[:]
	case [2]int{encodingISO88595, encodingWIN1251}:
		return iso2win1251[:]
	case [2]int{encodingWIN1251, encodingISO88595}:
		return win12512iso[:]
	case [2]int{encodingISO88595, encodingWIN866}:
		return iso2win866[:]
	case [2]int{encodingWIN866, encodingISO88595}:
		return win8662iso[:]
	case [2]int{encodingWIN1250, encodingLATIN2}:
		return win1250_2_iso88592[:]
	case [2]int{encodingLATIN2, encodingWIN1250}:
		return iso88592_2_win1250[:]
	}
	return nil
}
func micSingle(id int, toMIC bool) (byte, []byte) {
	switch id {
	case encodingLATIN1:
		return 0x81, nil
	case encodingLATIN2:
		return 0x82, nil
	case encodingLATIN3:
		return 0x83, nil
	case encodingLATIN4:
		return 0x84, nil
	case encodingKOI8R:
		return 0x8b, nil
	case encodingISO88595:
		if toMIC {
			return 0x8b, iso2koi[:]
		}
		return 0x8b, koi2iso[:]
	case encodingWIN1251:
		if toMIC {
			return 0x8b, win12512koi[:]
		}
		return 0x8b, koi2win1251[:]
	case encodingWIN866:
		if toMIC {
			return 0x8b, win8662koi[:]
		}
		return 0x8b, koi2win866[:]
	case encodingWIN1250:
		if toMIC {
			return 0x82, win1250_2_iso88592[:]
		}
		return 0x82, iso88592_2_win1250[:]
	}
	return 0, nil
}
func direct(src, dst int, s string, n int) (uint32, uint32, int, bool) {
	if tab := singleTable(src, dst); tab != nil {
		c := tab[s[0]-128]
		if c == 0 {
			return 0, 0, 0, false
		}
		return uint32(c), 0, n, false
	}
	if src == encodingEUCJIS2004 && dst == encodingSHIFTJIS2004 || src == encodingSHIFTJIS2004 && dst == encodingEUCJIS2004 {
		v, bad := jis2004(src, s, n)
		if bad {
			return 0, 0, 0, true
		}
		return v, 0, n, false
	}
	if src == encodingEUCJP && dst == encodingSJIS {
		return eucToSJIS(s, n), 0, n, false
	}
	if src == encodingSJIS && dst == encodingEUCJP {
		return sjisToEUC(s, n), 0, n, false
	}
	if src == encodingEUCTW && dst == encodingBIG5 || src == encodingBIG5 && dst == encodingEUCTW {
		v := taiwan(src, dst, s, n)
		if v == 0 {
			return 0, 0, 0, false
		}
		return v, 0, n, false
	}
	if dst == encodingMULEInternal {
		lc, tab := micSingle(src, true)
		if lc != 0 {
			c := s[0]
			if tab != nil {
				c = tab[c-128]
				if c == 0 {
					return 0, 0, 0, false
				}
			}
			return uint32(lc)<<8 | uint32(c), 0, n, false
		}
		switch src {
		case encodingEUCCN:
			return 0x910000 | Pack(s, 2), 0, n, false
		case encodingEUCKR:
			return 0x930000 | Pack(s, 2), 0, n, false
		case encodingEUCJP:
			return eucToMIC(s, n), 0, n, false
		case encodingSJIS:
			if n == 1 {
				return 0x8900 | uint32(s[0]), 0, n, false
			}
			e := sjisToEUC(s, n)
			if e == 0 {
				return 0, 0, n, false
			}
			if e > 0xffff {
				return 0x940000 | e&0xffff, 0, n, false
			}
			return 0x920000 | e, 0, n, false
		case encodingEUCTW, encodingBIG5:
			v := taiwan(src, dst, s, n)
			if v != 0 {
				return v, 0, n, false
			}
		}
	}
	if src == encodingMULEInternal {
		lc, tab := micSingle(dst, false)
		if lc != 0 {
			if n != 2 || s[0] != lc {
				return 0, 0, 0, false
			}
			c := s[1]
			if tab != nil {
				c = tab[c-128]
			}
			if c == 0 {
				return 0, 0, 0, false
			}
			return uint32(c), 0, n, false
		}
		switch dst {
		case encodingEUCCN:
			if s[0] == 0x91 {
				return Pack(s[1:], 2), 0, n, false
			}
		case encodingEUCKR:
			if s[0] == 0x93 {
				return Pack(s[1:], 2), 0, n, false
			}
		case encodingEUCJP:
			if v := micToEUC(s, n); v != 0 {
				return v, 0, n, false
			}
		case encodingSJIS:
			switch s[0] {
			case 0x89:
				return uint32(s[1]), 0, n, false
			case 0x92:
				return jisToSJIS(int(s[1]), int(s[2]), false), 0, n, false
			case 0x94:
				return jisToSJIS(int(s[1]), int(s[2]), true), 0, n, false
			}
		case encodingEUCTW, encodingBIG5:
			v := taiwan(src, dst, s, n)
			if v != 0 {
				return v, 0, n, false
			}
		}
	}
	return 0, 0, 0, false
}
func eucToMIC(s string, n int) uint32 {
	if s[0] == 0x8e {
		return 0x8900 | uint32(s[1])
	}
	if s[0] == 0x8f {
		return 0x940000 | Pack(s[1:], 2)
	}
	return 0x920000 | Pack(s, n)
}
func micToEUC(s string, n int) uint32 {
	switch s[0] {
	case 0x89:
		return 0x8e00 | uint32(s[1])
	case 0x92:
		return Pack(s[1:], 2)
	case 0x94:
		return 0x8f0000 | Pack(s[1:], 2)
	}
	return 0
}
