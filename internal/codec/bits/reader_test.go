package bits

import "testing"

// TestU: values read MSB first, and a read past the end or wider than 32 bits sets Err with Pos at the end.
func TestU(t *testing.T) {
	r := &Reader{Data: []byte{0xA5, 0x0F}}
	if v := r.U(4); v != 0xA || r.Pos != 4 {
		t.Fatalf("U(4) = %x at %d", v, r.Pos)
	}
	if v := r.U(8); v != 0x50 || r.Err {
		t.Fatalf("U(8) = %x, err %v", v, r.Err)
	}
	if v := r.U(5); v != 0 || !r.Err || r.Pos != 16 {
		t.Fatalf("past the end: %x, err %v, pos %d", v, r.Err, r.Pos)
	}
	r = &Reader{Data: make([]byte, 8)}
	if r.U(33); !r.Err || r.Pos != 64 {
		t.Fatalf("U(33): err %v, pos %d", r.Err, r.Pos)
	}
	r = &Reader{Data: []byte{0xFF, 0xFF, 0xFF, 0xFF}}
	if v := r.U(32); v != 0xFFFFFFFF || r.Err {
		t.Fatalf("U(32) = %x", v)
	}
}

// TestSkip: any count is passed over, and passing the end sets Err with Pos at the end.
func TestSkip(t *testing.T) {
	r := &Reader{Data: make([]byte, 10)}
	if r.Skip(79); r.Err || r.Pos != 79 {
		t.Fatalf("Skip(79): err %v, pos %d", r.Err, r.Pos)
	}
	if r.Skip(2); !r.Err || r.Pos != 80 {
		t.Fatalf("Skip past the end: err %v, pos %d", r.Err, r.Pos)
	}
}

// TestUESE: the Exp-Golomb codes, their limit of 31 leading zeros, and UEMax's bound.
func TestUESE(t *testing.T) {
	// 1, 010, 011, 00100, 00101 -> 0, 1, 2, 3, 4
	r := &Reader{Data: []byte{0xA6, 0x42, 0x80}}
	for want := uint32(0); want < 5; want++ {
		if v := r.UE(); v != want || r.Err {
			t.Fatalf("UE = %d, want %d (err %v)", v, want, r.Err)
		}
	}
	r = &Reader{Data: []byte{0xA6, 0x42, 0x80}}
	for _, want := range []int32{0, 1, -1, 2, -2} {
		if v := r.SE(); v != want {
			t.Fatalf("SE = %d, want %d", v, want)
		}
	}
	max := &Reader{Data: []byte{0, 0, 0, 1, 0xFF, 0xFF, 0xFF, 0xFE}}
	if v := max.UE(); v != 0xFFFFFFFE || max.Err {
		t.Fatalf("31 zeros: %x, err %v", v, max.Err)
	}
	over := &Reader{Data: []byte{0, 0, 0, 0, 0x80}}
	if v := over.UE(); v != 0 || !over.Err || over.Pos != 32 {
		t.Fatalf("32 zeros: %d, err %v, pos %d", v, over.Err, over.Pos)
	}
	if v := over.UE(); v != 0 || over.Pos != 32 {
		t.Fatalf("after Err: %d at %d", v, over.Pos)
	}
	r = &Reader{Data: []byte{0x20}}
	if v := r.UEMax(2); v != 0 || !r.Err {
		t.Fatalf("UEMax(2) of 3: %d, err %v", v, r.Err)
	}
}

// TestUVLC: the AV1 uvlc() code, 32 leading zeros or more yielding 0xFFFFFFFF.
func TestUVLC(t *testing.T) {
	r := &Reader{Data: []byte{0xA6}}
	for want := uint32(0); want < 3; want++ {
		if v := r.UVLC(); v != want {
			t.Fatalf("UVLC = %d, want %d", v, want)
		}
	}
	if v := (&Reader{Data: []byte{0, 0, 0, 0, 0x80}}).UVLC(); v != 0xFFFFFFFF {
		t.Fatalf("32 zeros: %x", v)
	}
	if r := (&Reader{Data: []byte{0, 0}}); r.UVLC() != 0 || !r.Err {
		t.Fatal("no closing one: want 0 and Err")
	}
}
