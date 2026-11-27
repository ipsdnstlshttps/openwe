package ui

// AppVersion is overridden by the release build.
var AppVersion = "0.1.2"

const Reset = "\x1b[0m"

func statusText(state string) string {
	switch state {
	case "error":
		return "failed"
	case "preparing":
		return "processing"
	case "waiting-vpn":
		return "waiting"
	}
	return state
}
