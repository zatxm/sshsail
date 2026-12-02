package rdp

import (
	"encoding/binary"
	"image"
	"testing"

	"github.com/zatxm/sshsail/internal/rdpcore/protocol/orders"
)

func TestROPCompositorImplementsTruthTable(t *testing.T) {
	for op := range 256 {
		logic := compileROP(byte(op))
		for inputs := range 8 {
			var bits [3]uint32
			for index := range bits {
				bits[index] = 0 - uint32(inputs>>index&1)
			}
			want := 0xff000000 | (0-uint32(op>>inputs&1))&0xffffff
			if got := logic.apply(bits[2], bits[1], bits[0]); got != want {
				t.Fatalf("op %02x inputs %03b = %08x, want %08x", op, inputs, got, want)
			}
		}
	}
}

func TestOverlappingScreenROPReportsDamageWithoutPixelCopy(t *testing.T) {
	f := NewFramebuffer(5, 3)
	c := &Client{framebuf: f}
	var damage image.Rectangle
	c.OnDamage(func(x, y, w, h int) { damage = image.Rect(x, y, x+w, y+h) })
	before := [5]uint32{0xff000011, 0xff000022, 0xff000044, 0xff000088, 0xff000100}
	for i, px := range before {
		binary.LittleEndian.PutUint32(f.scanline(i, 1, 1), px)
	}
	order := orders.DecoderState{ScrBlt: orders.ScrBltState{Left: 1, Top: 1, Width: 4, Height: 1, SrcTop: 1, Rop: 0x66}}
	c.executeOrder(&order, &orders.Order{Type: orders.OrderScrBlt})
	for i := 1; i < 5; i++ {
		want := before[i] ^ before[i-1] | 0xff000000
		if got := binary.LittleEndian.Uint32(f.scanline(i, 1, 1)); got != want {
			t.Fatalf("pixel %d = %08x, want %08x", i, got, want)
		}
	}
	if damage != image.Rect(1, 1, 5, 2) || c.scrBltBuf != nil {
		t.Fatalf("damage=%v, scratch=%d", damage, len(c.scrBltBuf))
	}
}
