package windows

// CheckNetworkReleased verifies that the stopped service no longer owns
// addresses or routes on the Openwe adapter.
func CheckNetworkReleased() error {
	return verifyNetworkReleased()
}
