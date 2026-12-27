package doctor

// SetProbeAddr sends test requests elsewhere and returns the undo.
func SetProbeAddr(scheme, addr string) func() {
	old := probeAddrs[scheme]
	probeAddrs[scheme] = addr
	return func() { probeAddrs[scheme] = old }
}

// SetCommonPorts replaces the ports that are tried and returns the undo.
func SetCommonPorts(ports ...string) func() {
	old := commonPorts
	commonPorts = ports
	return func() { commonPorts = old }
}
