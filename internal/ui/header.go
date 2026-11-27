package ui

func headerCoreLabel(feed StatusFeed) string {
	if source, ok := feed.(interface{ CoreLabel() string }); ok {
		return source.CoreLabel()
	}
	return "Xray —"
}
