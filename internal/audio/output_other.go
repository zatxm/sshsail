//go:build android || ios || (!windows && !darwin && (!linux || (!amd64 && !arm64)))

package audio

func platformDevice(Format) (device, error) { return nil, ErrUnsupported }
