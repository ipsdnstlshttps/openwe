package app

type uiSettings struct {
	Theme       string `json:"theme,omitempty"`
	NoAnimation bool   `json:"noAnimation,omitempty"`
	NoPhrases   bool   `json:"noPhrases,omitempty"`
}

func (c *Controller) UIOptions() (theme string, animation, phrases bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.appearance.Theme, !c.appearance.NoAnimation, !c.appearance.NoPhrases
}
