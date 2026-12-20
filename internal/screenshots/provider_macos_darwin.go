//go:build darwin

package screenshots

func newMacOSProvider() (Provider, error) {
	return &MacOSProvider{}, nil
}

func isMacOSProvider(p Provider) bool {
	_, ok := p.(*MacOSProvider)
	return ok
}
