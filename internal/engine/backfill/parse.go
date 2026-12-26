package backfill

import (
	"math/big"
	"strings"
)

// parseDecimalBigInt 安全解析十进制整数字符串为 *big.Int，避免 float 精度丢失。
// parseDecimalBigInt parses a decimal integer string into *big.Int without floating-point loss.
func parseDecimalBigInt(raw string) (*big.Int, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, false
	}
	val, ok := new(big.Int).SetString(s, 10)
	return val, ok
}
