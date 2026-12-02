package orders

import "testing"

func TestPrimaryStateAndSecondaryPacketBoundaries(t *testing.T) {
	var state DecoderState
	data := []byte{
		0x09, OrderOpaqueRect, 0x7f, // full frame
		4, 0, 6, 0, 12, 0, 14, 0, 0xff, 0x80, 0x10,
		0x36, 1, 0, 0, 0, // alternate-secondary frame marker
		3, 0xfa, 0xff, 42, 0, SecondaryCacheBrush, 0x92, // isolated secondary body
		0x15, 0x01, 0x03, 0, 0, 0, 0, 0xff, // bounds and a signed left delta
	}
	var count int
	DecodeOrders(&state, data, 4, func(s *DecoderState, order *Order) {
		count++
		switch count {
		case 1:
			if s.OpaqueRect.Left != 4 || s.OpaqueRect.Height != 14 || order.HasBounds {
				t.Fatalf("unexpected rectangle: %+v", s.OpaqueRect)
			}
		case 2:
			if !order.IsSecondary || len(order.SecData) != 1 || order.SecData[0] != 0x92 || order.ExtraFlags != 42 {
				t.Fatalf("unexpected secondary order: %+v", order)
			}
		case 3:
			if !order.HasBounds || s.Bounds.Left != 0 || s.Bounds.Top != 0 || s.OpaqueRect.Left != 3 || s.OpaqueRect.ColorR != 0xff {
				t.Fatalf("bounded order lost state: %+v %+v", s.OpaqueRect, s.Bounds)
			}
		}
	})
	if count != 3 || state.DebugBailReason != "" {
		t.Fatalf("decoded %d orders, failure %q", count, state.DebugBailReason)
	}
}
