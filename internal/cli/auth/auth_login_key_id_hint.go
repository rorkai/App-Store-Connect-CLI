package auth

import (
	"path/filepath"
	"strings"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/lazyregexp"
)

var authKeyFileNamePattern = &lazyregexp.Regexp{Expr: `^AuthKey_([A-Z0-9]{10})\.p8$`}

func keyIDHintFromKeyPath(keyPath string) string {
	match := authKeyFileNamePattern.FindStringSubmatch(filepath.Base(strings.TrimSpace(keyPath)))
	if match == nil {
		return ""
	}
	return match[1]
}
