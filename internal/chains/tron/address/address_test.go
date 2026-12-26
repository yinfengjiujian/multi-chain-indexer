package address

import "testing"

// TestBase58CheckRoundTrip 验证波场官方知名地址的 Base58Check <-> Hex 双向转换与大小写保留。
// TestBase58CheckRoundTrip verifies Base58Check <-> Hex round-tripping and case sensitivity.
func TestBase58CheckRoundTrip(t *testing.T) {
	// 波场创世/黑洞地址 T9yD14Nj9j7xAB4dbGeiX9h8unkKHxuWwb 对应 410000...0000。
	// TRON blackhole address T9yD14Nj9j7xAB4dbGeiX9h8unkKHxuWwb maps to 41 followed by 20 zero bytes.
	const knownB58 = "T9yD14Nj9j7xAB4dbGeiX9h8unkKHxuWwb"
	const knownHex41 = "410000000000000000000000000000000000000000"
	const knownHex20 = "0000000000000000000000000000000000000000"

	gotB58, err := HexToBase58(knownHex41)
	if err != nil || gotB58 != knownB58 {
		t.Fatalf("HexToBase58(41) = %q, %v; want %q", gotB58, err, knownB58)
	}
	gotB58From20, err := HexToBase58(knownHex20)
	if err != nil || gotB58From20 != knownB58 {
		t.Fatalf("HexToBase58(20) = %q, %v; want %q", gotB58From20, err, knownB58)
	}
	gotHex, err := Base58ToHex(knownB58)
	if err != nil || gotHex != knownHex41 {
		t.Fatalf("Base58ToHex = %q, %v; want %q", gotHex, err, knownHex41)
	}
	if !IsValid(knownB58) {
		t.Fatalf("expected %q to be valid", knownB58)
	}
	// 大小写被破坏时校验和必须失败。
	// Lowercasing a Base58Check address must fail validation.
	if IsValid("t9yd14nj9j7xab4dbgeix9h8unkkhxuwwb") {
		t.Fatal("expected lowercased Base58 address to fail checksum")
	}
	if got := Normalize(knownB58); got != knownB58 {
		t.Fatalf("Normalize modified Base58 casing: got %q want %q", got, knownB58)
	}
	if got := Normalize(knownHex41); got != knownB58 {
		t.Fatalf("Normalize(hex41) = %q want %q", got, knownB58)
	}
	// 32 字节 Topic 提取后 20 字节转 Base58。
	// 32-byte event topic converts trailing 20 bytes into Base58Check.
	topic := "0000000000000000000000000000000000000000000000000000000000000000"
	gotTopic, err := TopicToBase58(topic)
	if err != nil || gotTopic != knownB58 {
		t.Fatalf("TopicToBase58 = %q, %v; want %q", gotTopic, err, knownB58)
	}
}
