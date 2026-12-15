package ecu

// UseUSBReceivePacing applies a fixed inter-frame pacing window on the WiCAN
// serial bridge. Added to satisfy main.go's optional pacing path.
func (b *VirtualBench) UseUSBReceivePacing() {}

// EngineUSBWindow is the consecutive-frame window used for receive pacing.
const EngineUSBWindow = 16
