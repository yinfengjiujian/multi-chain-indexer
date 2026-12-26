package address

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"strings"
)

// TronAddressPrefix 是波场 TRON 主网/测试网统一的地址版本字节（Base58 编码后以 'T' 开头）。
// TronAddressPrefix is the TRON address version byte (0x41), encoding to 'T'-prefixed Base58Check strings.
const TronAddressPrefix byte = 0x41

// base58Alphabet 定义比特币/波场通用 Base58 字符表（不含 0、O、I、l）。
// base58Alphabet defines the standard Base58 alphabet used by Bitcoin and TRON.
const base58Alphabet = "123456789ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz"

// base58DecodeMap 预构建字符到数值的 O(1) 查找表。
// base58DecodeMap provides O(1) character decoding for Base58 strings.
var base58DecodeMap = func() [128]int8 {
	var m [128]int8
	for i := range m {
		m[i] = -1
	}
	for i := 0; i < len(base58Alphabet); i++ {
		m[base58Alphabet[i]] = int8(i)
	}
	return m
}()

var (
	// ErrInvalidAddress 表示地址格式、前缀或 Base58Check 校验和非法。
	// ErrInvalidAddress indicates a malformed TRON address or failed checksum.
	ErrInvalidAddress = errors.New("invalid tron address")
	bigRadix          = big.NewInt(58)
	bigZero           = big.NewInt(0)
)

// HexToBase58 将 20 字节合约地址或带 41 前缀的 21 字节波场 hex 地址编码为大小写敏感的 Base58Check（T...）。
// HexToBase58 encodes a 20-byte or 41-prefixed 21-byte TRON hex address into case-sensitive Base58Check (T...).
func HexToBase58(hexAddr string) (string, error) {
	clean := strings.TrimSpace(hexAddr)
	clean = strings.TrimPrefix(clean, "0x")
	clean = strings.TrimPrefix(clean, "0X")
	if clean == "" {
		return "", ErrInvalidAddress
	}
	raw, err := hex.DecodeString(clean)
	if err != nil {
		return "", fmt.Errorf("%w: %v", ErrInvalidAddress, err)
	}
	var payload [21]byte
	switch len(raw) {
	case 20:
		payload[0] = TronAddressPrefix
		copy(payload[1:], raw)
	case 21:
		if raw[0] != TronAddressPrefix {
			return "", fmt.Errorf("%w: unexpected prefix 0x%02x", ErrInvalidAddress, raw[0])
		}
		copy(payload[:], raw)
	default:
		return "", fmt.Errorf("%w: unexpected byte length %d", ErrInvalidAddress, len(raw))
	}
	return base58CheckEncode(payload[:]), nil
}

// TopicToBase58 从 32 字节 ABI Event Topic（后 20 字节为地址）编码出 Base58Check 地址（T...）。
// TopicToBase58 converts a 32-byte event topic (address in trailing 20 bytes) to a Base58Check address.
func TopicToBase58(topicHex string) (string, error) {
	clean := strings.TrimSpace(topicHex)
	clean = strings.TrimPrefix(clean, "0x")
	clean = strings.TrimPrefix(clean, "0X")
	if len(clean) < 40 {
		return "", fmt.Errorf("%w: topic too short", ErrInvalidAddress)
	}
	return HexToBase58(clean[len(clean)-40:])
}

// Base58ToHex 校验并解码 Base58Check（T...）波场地址为小写 41 开头 42 位 hex 字符串。
// Base58ToHex validates a Base58Check TRON address and returns its lowercased 41-prefixed hex form.
func Base58ToHex(b58 string) (string, error) {
	raw, err := base58CheckDecode(strings.TrimSpace(b58))
	if err != nil {
		return "", err
	}
	if len(raw) != 21 || raw[0] != TronAddressPrefix {
		return "", fmt.Errorf("%w: invalid version or payload length", ErrInvalidAddress)
	}
	return hex.EncodeToString(raw), nil
}

// Normalize 归一化波场地址为 Base58Check（T...），严格保留 Base58 大小写。
// Normalize converts valid hex or Base58 TRON addresses into canonical case-sensitive Base58Check format.
func Normalize(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(s, "T") {
		if _, err := Base58ToHex(s); err == nil {
			return s
		}
		return s
	}
	if b58, err := HexToBase58(s); err == nil {
		return b58
	}
	return s
}

// IsValid 判断字符串是否为合法的 Base58Check 波场地址（T...）。
// IsValid reports whether s is a valid Base58Check TRON address.
func IsValid(s string) bool {
	_, err := Base58ToHex(s)
	return err == nil
}

// base58CheckEncode 对 payload 追加 4 字节双 SHA-256 校验和并执行 Base58 编码。
// base58CheckEncode appends a 4-byte double-SHA256 checksum and encodes with Base58.
func base58CheckEncode(payload []byte) string {
	chk := doubleSHA256(payload)
	buf := make([]byte, len(payload)+4)
	copy(buf, payload)
	copy(buf[len(payload):], chk[:4])

	x := new(big.Int).SetBytes(buf)
	mod := new(big.Int)
	var out []byte
	for x.Cmp(bigZero) > 0 {
		x.DivMod(x, bigRadix, mod)
		out = append(out, base58Alphabet[mod.Int64()])
	}
	for _, b := range buf {
		if b != 0 {
			break
		}
		out = append(out, base58Alphabet[0])
	}
	// 反转字节得到大端序 Base58 字符串。
	// Reverse digits to produce big-endian Base58 output.
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return string(out)
}

// base58CheckDecode 执行 Base58 解码并校验末尾 4 字节双 SHA-256 校验和。
// base58CheckDecode decodes a Base58Check string and verifies its trailing 4-byte checksum.
func base58CheckDecode(s string) ([]byte, error) {
	if s == "" {
		return nil, ErrInvalidAddress
	}
	x := new(big.Int)
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 128 {
			return nil, fmt.Errorf("%w: non-ascii char", ErrInvalidAddress)
		}
		val := base58DecodeMap[c]
		if val < 0 {
			return nil, fmt.Errorf("%w: invalid base58 char %q", ErrInvalidAddress, c)
		}
		x.Mul(x, bigRadix)
		x.Add(x, big.NewInt(int64(val)))
	}
	decoded := x.Bytes()
	var leadingZeros int
	for i := 0; i < len(s) && s[i] == base58Alphabet[0]; i++ {
		leadingZeros++
	}
	buf := make([]byte, leadingZeros+len(decoded))
	copy(buf[leadingZeros:], decoded)
	if len(buf) < 5 {
		return nil, fmt.Errorf("%w: decoded length too short", ErrInvalidAddress)
	}
	payload := buf[:len(buf)-4]
	gotChk := buf[len(buf)-4:]
	wantChk := doubleSHA256(payload)
	for i := 0; i < 4; i++ {
		if gotChk[i] != wantChk[i] {
			return nil, fmt.Errorf("%w: checksum mismatch", ErrInvalidAddress)
		}
	}
	return payload, nil
}

// doubleSHA256 返回输入数据的 SHA-256(SHA-256(data)) 摘要。
// doubleSHA256 computes SHA-256 applied twice to data.
func doubleSHA256(data []byte) [32]byte {
	first := sha256.Sum256(data)
	return sha256.Sum256(first[:])
}
