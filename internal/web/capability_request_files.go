package web

import (
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/net/html"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/lazyregexp"
)

// CapabilityRequestMaxFileBytes bounds a file whose field states no limit.
// Apple's forms allow 2 or 5 MB.
const CapabilityRequestMaxFileBytes = 20 << 20

// CapabilityRequestFile is a file given as the answer to a file field.
type CapabilityRequestFile struct {
	Field string
	Name  string // base name
	Data  []byte
}

// capabilityRequestFileTypes are the types a browser names for the extensions
// Apple's forms accept.
var capabilityRequestFileTypes = map[string]string{
	".docx":  "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
	".jpeg":  "image/jpeg",
	".jpg":   "image/jpeg",
	".pages": "application/vnd.apple.pages",
	".pdf":   "application/pdf",
	".png":   "image/png",
	".tif":   "image/tiff",
	".tiff":  "image/tiff",
}

// capabilityRequestImageHeaders are the first bytes of each image type.
var capabilityRequestImageHeaders = map[string][]string{
	"image/jpeg": {"\xff\xd8\xff"},
	"image/png":  {"\x89PNG\r\n\x1a\n"},
	"image/tiff": {"II*\x00", "MM\x00*"},
}

var (
	capabilityRequestSizeLimit = &lazyregexp.Regexp{Expr: `(?i)\b(\d{1,4}(?:\.\d+)?)\s*(KB|MB)\b`}
	capabilityRequestExtension = &lazyregexp.Regexp{Expr: `(?i)\.[a-z0-9]+\b`}
)

// capabilityRequestFileRules reads which files a file input takes. The accept
// attribute can be wider than the page's own check: image/jpeg with the message
// "This file must be a .JPG." refuses .jpeg, so named extensions win over types.
func capabilityRequestFileRules(node *html.Node) (accept []string, maxBytes int64) {
	for token := range strings.SplitSeq(htmlAttr(node, "accept"), ",") {
		if token = strings.ToLower(strings.TrimSpace(token)); token != "" {
			accept = append(accept, token)
		}
	}
	if !slices.ContainsFunc(accept, func(token string) bool { return strings.HasPrefix(token, ".") }) {
		message := strings.ToLower(htmlAttr(node, "data-error-message-file-extension"))
		if named := capabilityRequestExtension.FindAllString(message, -1); len(named) > 0 {
			accept = named
		}
	}
	if match := capabilityRequestSizeLimit.FindStringSubmatch(htmlAttr(node, "data-error-message-file-size")); match != nil {
		// The page's script counts 1024 bytes to a kilobyte.
		size, _ := strconv.ParseFloat(match[1], 64)
		if size *= 1024; strings.EqualFold(match[2], "MB") {
			size *= 1024
		}
		maxBytes = int64(size)
	}
	return accept, maxBytes
}

func capabilityRequestFileType(name string) string {
	if fileType, ok := capabilityRequestFileTypes[strings.ToLower(filepath.Ext(name))]; ok {
		return fileType
	}
	return "application/octet-stream"
}

// checkCapabilityRequestFile returns what is wrong with a file, or "".
func checkCapabilityRequestFile(field asc.WebCapabilityRequestField, file CapabilityRequestFile) string {
	limit := int64(CapabilityRequestMaxFileBytes)
	if field.MaxBytes > 0 {
		limit = min(limit, field.MaxBytes)
	}
	extension, fileType := strings.ToLower(filepath.Ext(file.Name)), capabilityRequestFileType(file.Name)
	accepted := len(field.Accept) == 0 || slices.ContainsFunc(field.Accept, func(token string) bool {
		if family, ok := strings.CutSuffix(token, "*"); ok {
			return strings.HasPrefix(fileType, family)
		}
		return token == extension || token == fileType
	})
	headers := capabilityRequestImageHeaders[fileType]
	switch {
	case !accepted:
		return fmt.Sprintf("%q is not an accepted file type (%s).", file.Name, strings.Join(field.Accept, ", "))
	case len(file.Data) == 0:
		return fmt.Sprintf("%q is empty.", file.Name)
	case int64(len(file.Data)) > limit:
		return fmt.Sprintf("%q is larger than %d bytes.", file.Name, limit)
	case headers != nil && !slices.ContainsFunc(headers, func(header string) bool { return strings.HasPrefix(string(file.Data[:min(len(file.Data), 8)]), header) }):
		return fmt.Sprintf("The content of %q is not %s.", file.Name, fileType)
	}
	return ""
}
