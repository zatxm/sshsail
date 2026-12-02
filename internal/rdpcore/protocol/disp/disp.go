package disp

import (
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"sync"
)

const ChannelName = "Microsoft::Windows::RDS::DisplayControl"

const (
	TypeCaps             uint32 = 5
	TypeMonitorLayout    uint32 = 2
	MonitorLayoutPrimary uint32 = 1
	layoutBytes                 = 40
)

type CapsPDU struct {
	MaxNumMonitors        uint32
	MaxMonitorAreaFactorA uint32
	MaxMonitorAreaFactorB uint32
	MaxMonitorAreaSize    uint64
}

type MonitorLayout struct {
	Left, Top                             int32
	Width, Height                         uint32
	PhysicalWidth, PhysicalHeight         uint32
	Flags, Orientation                    uint32
	DesktopScaleFactor, DeviceScaleFactor uint32
}

// DecodeCaps reads the three display limits in MS-RDPEDISP. Accept the
// 16-byte legacy shape for peers that send an area in a single field.
func DecodeCaps(p []byte) (*CapsPDU, error) {
	if len(p) < 16 || binary.LittleEndian.Uint32(p) != TypeCaps {
		return nil, errors.New("invalid RDP display capabilities")
	}
	size := int(binary.LittleEndian.Uint32(p[4:]))
	if size != len(p) || size != 16 && size != 20 {
		return nil, errors.New("invalid RDP display capabilities length")
	}
	maxMonitors := binary.LittleEndian.Uint32(p[8:])
	a := binary.LittleEndian.Uint32(p[12:])
	caps := &CapsPDU{MaxNumMonitors: maxMonitors, MaxMonitorAreaFactorA: a, MaxMonitorAreaSize: uint64(a)}
	if size == 20 {
		b := binary.LittleEndian.Uint32(p[16:])
		caps.MaxMonitorAreaFactorB = b
		perMonitor := uint64(a) * uint64(b)
		caps.MaxMonitorAreaSize = uint64(maxMonitors) * perMonitor
		if maxMonitors != 0 && perMonitor > math.MaxUint64/uint64(maxMonitors) {
			caps.MaxMonitorAreaSize = math.MaxUint64
		}
	}
	return caps, nil
}

func EncodeMonitorLayout(monitors []MonitorLayout) []byte {
	length := 16 + layoutBytes*len(monitors)
	out := make([]byte, 0, length)
	out = binary.LittleEndian.AppendUint32(out, TypeMonitorLayout)
	out = binary.LittleEndian.AppendUint32(out, uint32(length))
	out = binary.LittleEndian.AppendUint32(out, layoutBytes)
	out = binary.LittleEndian.AppendUint32(out, uint32(len(monitors)))
	for _, m := range monitors {
		for _, field := range [...]uint32{
			m.Flags, uint32(m.Left), uint32(m.Top), m.Width, m.Height,
			m.PhysicalWidth, m.PhysicalHeight, m.Orientation,
			m.DesktopScaleFactor, m.DeviceScaleFactor,
		} {
			out = binary.LittleEndian.AppendUint32(out, field)
		}
	}
	return out
}

type Handler struct {
	mu     sync.Mutex
	caps   *CapsPDU
	ready  func()
	send   func([]byte) error
	logger *slog.Logger
}

func NewHandler(send func([]byte) error, log *slog.Logger) *Handler {
	return &Handler{send: send, logger: log}
}

func (h *Handler) ProcessPDU(data []byte) {
	caps, err := DecodeCaps(data)
	if err != nil {
		if h.logger != nil {
			h.logger.Debug("display control packet ignored", "error", err)
		}
		return
	}
	h.mu.Lock()
	h.caps = caps
	notify := h.ready
	h.ready = nil
	h.mu.Unlock()
	if notify != nil {
		notify()
	}
}

func (h *Handler) OnReady(fn func()) {
	h.mu.Lock()
	received := h.caps != nil
	if !received {
		h.ready = fn
	}
	h.mu.Unlock()
	if received && fn != nil {
		fn()
	}
}

func (h *Handler) Ready() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.caps != nil
}

func (h *Handler) Caps() *CapsPDU {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.caps == nil {
		return nil
	}
	copy := *h.caps
	return &copy
}

func (h *Handler) Resize(width, height uint32) error {
	return h.ResizeMulti([]MonitorLayout{{
		Flags: MonitorLayoutPrimary, Width: width, Height: height,
	}})
}

func (h *Handler) ResizeWithDPI(width, height, desktopScale, deviceScale uint32) error {
	width, height = layoutSize(width, height)
	factor := desktopScale
	if factor == 0 {
		factor = 100
	}
	dpi := 96 * float64(factor) / 100
	return h.ResizeMulti([]MonitorLayout{{
		Flags: MonitorLayoutPrimary, Width: width, Height: height,
		PhysicalWidth: millimeters(width, dpi), PhysicalHeight: millimeters(height, dpi),
		DesktopScaleFactor: factor, DeviceScaleFactor: deviceScale,
	}})
}

func layoutSize(width, height uint32) (uint32, uint32) {
	return min(max(width, 200), 8192) &^ 1, min(max(height, 200), 8192)
}

func millimeters(pixels uint32, dpi float64) uint32 {
	return uint32(math.Round(float64(pixels) * 25.4 / dpi))
}

func (h *Handler) ResizeMulti(monitors []MonitorLayout) error {
	h.mu.Lock()
	caps := h.caps
	h.mu.Unlock() // The snapshot is immutable.
	if caps == nil {
		return errors.New("RDP display capabilities are not ready")
	}
	if len(monitors) == 0 {
		return errors.New("RDP display layout is empty")
	}
	if caps.MaxNumMonitors != 0 && uint64(len(monitors)) > uint64(caps.MaxNumMonitors) {
		return fmt.Errorf("RDP display layout exceeds the server limit of %d monitors", caps.MaxNumMonitors)
	}
	layout := make([]MonitorLayout, len(monitors))
	primary, pixels := 0, uint64(0)
	for i, monitor := range monitors {
		if monitor.Flags&MonitorLayoutPrimary != 0 {
			primary++
		}
		monitor.Width, monitor.Height = layoutSize(monitor.Width, monitor.Height)
		if monitor.PhysicalWidth == 0 {
			monitor.PhysicalWidth = millimeters(monitor.Width, 75)
		}
		if monitor.PhysicalHeight == 0 {
			monitor.PhysicalHeight = millimeters(monitor.Height, 75)
		}
		if monitor.DesktopScaleFactor == 0 {
			monitor.DesktopScaleFactor = 100
		}
		if monitor.DeviceScaleFactor == 0 {
			monitor.DeviceScaleFactor = 100
		}
		pixels += uint64(monitor.Width) * uint64(monitor.Height)
		layout[i] = monitor
	}
	if primary != 1 {
		return errors.New("RDP display layout needs exactly one primary monitor")
	}
	if caps.MaxMonitorAreaSize != 0 && pixels > caps.MaxMonitorAreaSize {
		return fmt.Errorf("RDP display layout exceeds the server limit of %d pixels", caps.MaxMonitorAreaSize)
	}
	return h.send(EncodeMonitorLayout(layout))
}
