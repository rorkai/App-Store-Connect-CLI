package snitch

import (
	"encoding/xml"
	"errors"
	"io"
	"strings"
)

var (
	xmlCredentialElementStart = lazyMustCompile(`(?i)<(?:[a-z_][a-z0-9_.-]*:)?` + structuredCredentialName + `(?:[ \t\r\n/>])`)
	xmlCredentialName         = lazyMustCompile(`(?i)^(?:` + structuredCredentialName + `)$`)
	xmlElementStart           = lazyMustCompile(`<[a-zA-Z_:][a-zA-Z0-9_.:-]*(?:[ \t\r\n/>])`)
	xmlAttribute              = lazyMustCompile(`(?s)(?:^|[ \t\r\n])([a-zA-Z_:][a-zA-Z0-9_.:-]*)[ \t\r\n]*=[ \t\r\n]*(?:"([^"]*)"|'([^']*)')`)
)

func redactPlistCredentialValues(value string) (string, bool) {
	redacted := value
	changed := false
	for searchStart := 0; searchStart < len(redacted); {
		relativeKey := strings.Index(redacted[searchStart:], "<key")
		if relativeKey < 0 {
			break
		}
		keyStart := searchStart + relativeKey
		contentStart, contentEnd, elementEnd, valid := findPlistCredentialValue(redacted, keyStart)
		if !valid || contentStart == contentEnd || redacted[contentStart:contentEnd] == redactionMarker {
			searchStart = keyStart + len("<key")
			continue
		}

		redacted = redacted[:contentStart] + redactionMarker + redacted[contentEnd:]
		changed = true
		searchStart = elementEnd - (contentEnd - contentStart) + len(redactionMarker)
	}
	return redacted, changed
}

func decodeXMLStartElement(text string, elementStart int) (*xml.Decoder, xml.StartElement, int, bool) {
	decoder := xml.NewDecoder(strings.NewReader(text[elementStart:]))
	first, err := decoder.Token()
	element, validElement := first.(xml.StartElement)
	if err != nil || !validElement {
		return nil, xml.StartElement{}, 0, false
	}
	return decoder, element, elementStart + int(decoder.InputOffset()), true
}

func redactXMLCredentialElements(value string) (string, bool) {
	redacted := value
	changed := false
	for searchStart := 0; searchStart < len(redacted); {
		match := xmlCredentialElementStart.FindStringIndex(redacted[searchStart:])
		if match == nil {
			break
		}

		elementStart := searchStart + match[0]
		decoder, element, contentStart, ok := decodeXMLStartElement(redacted, elementStart)
		if !ok || !xmlCredentialName.MatchString(element.Name.Local) {
			searchStart = elementStart + 1
			continue
		}

		_, contentEnd, elementEnd, valid := findXMLElementEnd(decoder, elementStart, contentStart)
		if !valid {
			searchStart = elementStart + 1
			continue
		}
		if next, attributeChanged, delta := redactXMLElementValueAttribute(redacted, elementStart, contentStart, element); attributeChanged {
			redacted = next
			contentStart += delta
			contentEnd += delta
			elementEnd += delta
			changed = true
		}
		if contentStart == contentEnd || redacted[contentStart:contentEnd] == redactionMarker {
			searchStart = elementEnd
			continue
		}

		redacted = redacted[:contentStart] + redactionMarker + redacted[contentEnd:]
		changed = true
		searchStart = elementEnd - (contentEnd - contentStart) + len(redactionMarker)
	}
	return redacted, changed
}

func redactXMLElementValueAttribute(value string, elementStart, elementEnd int, element xml.StartElement) (string, bool, int) {
	attributeMatches := xmlAttribute.FindAllStringSubmatchIndex(value[elementStart:elementEnd], -1)
	if len(attributeMatches) != len(element.Attr) {
		return value, false, 0
	}
	for index, attribute := range element.Attr {
		if !strings.EqualFold(attribute.Name.Local, "value") {
			continue
		}
		valueStart, valueEnd := xmlAttributeValueSpan(attributeMatches[index])
		if valueStart < 0 || valueEnd < valueStart {
			return value, false, 0
		}
		valueStart += elementStart
		valueEnd += elementStart
		if value[valueStart:valueEnd] == "" || value[valueStart:valueEnd] == redactionMarker {
			return value, false, 0
		}
		return value[:valueStart] + redactionMarker + value[valueEnd:], true, len(redactionMarker) - (valueEnd - valueStart)
	}
	return value, false, 0
}

// xmlAttributeValueSpan returns the bounds of the double- or single-quoted
// value in a match of xmlAttribute.
func xmlAttributeValueSpan(match []int) (int, int) {
	if match[4] >= 0 {
		return match[4], match[5]
	}
	return match[6], match[7]
}

func redactXMLCredentialAttributes(value string) (string, bool) {
	redacted := value
	changed := false
	for searchStart := 0; searchStart < len(redacted); {
		match := xmlElementStart.FindStringIndex(redacted[searchStart:])
		if match == nil {
			break
		}

		elementStart := searchStart + match[0]
		decoder, element, elementEnd, ok := decodeXMLStartElement(redacted, elementStart)
		if !ok {
			searchStart = elementStart + 1
			continue
		}

		attributeMatches := xmlAttribute.FindAllStringSubmatchIndex(redacted[elementStart:elementEnd], -1)
		if len(attributeMatches) != len(element.Attr) {
			searchStart = elementEnd
			continue
		}

		sensitiveKey := false
		valueAttribute := -1
		for index, attribute := range element.Attr {
			switch strings.ToLower(attribute.Name.Local) {
			case "key", "name":
				if sensitiveAssignmentHeaderName.MatchString(attribute.Value) {
					sensitiveKey = true
				}
			case "value":
				valueAttribute = index
			}
		}
		if !sensitiveKey {
			searchStart = elementEnd
			continue
		}
		if valueAttribute < 0 {
			contentStart := elementEnd
			_, contentEnd, fullElementEnd, valid := findXMLElementEnd(decoder, elementStart, contentStart)
			if !valid || contentEnd <= contentStart || strings.TrimSpace(redacted[contentStart:contentEnd]) == "" || redacted[contentStart:contentEnd] == redactionMarker {
				searchStart = elementEnd
				continue
			}
			redacted = redacted[:contentStart] + redactionMarker + redacted[contentEnd:]
			changed = true
			searchStart = fullElementEnd - (contentEnd - contentStart) + len(redactionMarker)
			continue
		}

		valueStart, valueEnd := xmlAttributeValueSpan(attributeMatches[valueAttribute])
		valueStart += elementStart
		valueEnd += elementStart
		if redacted[valueStart:valueEnd] == redactionMarker {
			searchStart = elementEnd
			continue
		}

		redacted = redacted[:valueStart] + redactionMarker + redacted[valueEnd:]
		changed = true
		searchStart = elementEnd - (valueEnd - valueStart) + len(redactionMarker)
	}
	return redacted, changed
}

func findPlistCredentialValue(value string, keyStart int) (int, int, int, bool) {
	decoder := xml.NewDecoder(strings.NewReader(value[keyStart:]))
	first, err := decoder.Token()
	keyElement, validKeyElement := first.(xml.StartElement)
	if err != nil || !validKeyElement || keyElement.Name.Local != "key" {
		return 0, 0, 0, false
	}

	var keyText strings.Builder
	for {
		token, tokenErr := decoder.Token()
		if tokenErr != nil {
			return 0, 0, 0, false
		}
		switch typed := token.(type) {
		case xml.CharData:
			keyText.Write(typed)
		case xml.Comment, xml.ProcInst, xml.Directive:
		case xml.EndElement:
			if typed.Name != keyElement.Name {
				return 0, 0, 0, false
			}
			if !sensitiveAssignmentHeaderName.MatchString(strings.TrimSpace(keyText.String())) {
				return 0, 0, 0, false
			}
			goto findValue
		default:
			return 0, 0, 0, false
		}
	}

findValue:
	for {
		token, tokenErr := decoder.Token()
		if tokenErr != nil {
			return 0, 0, 0, false
		}
		switch typed := token.(type) {
		case xml.CharData:
			if strings.TrimSpace(string(typed)) != "" {
				return 0, 0, 0, false
			}
		case xml.Comment, xml.ProcInst, xml.Directive:
		case xml.StartElement:
			contentStart := keyStart + int(decoder.InputOffset())
			return findXMLElementEnd(decoder, keyStart, contentStart)
		default:
			return 0, 0, 0, false
		}
	}
}

func findXMLElementEnd(decoder *xml.Decoder, offsetBase, contentStart int) (int, int, int, bool) {
	for depth := 1; depth > 0; {
		tokenStart := offsetBase + int(decoder.InputOffset())
		token, tokenErr := decoder.Token()
		if tokenErr != nil {
			if isTruncatedXML(tokenErr) {
				contentEnd := offsetBase + int(decoder.InputOffset())
				return contentStart, contentEnd, contentEnd, true
			}
			return 0, 0, 0, false
		}
		switch token.(type) {
		case xml.StartElement:
			depth++
		case xml.EndElement:
			depth--
			if depth == 0 {
				return contentStart, tokenStart, offsetBase + int(decoder.InputOffset()), true
			}
		}
	}
	return 0, 0, 0, false
}

func isTruncatedXML(err error) bool {
	if errors.Is(err, io.EOF) {
		return true
	}
	var syntaxError *xml.SyntaxError
	return errors.As(err, &syntaxError) && strings.EqualFold(syntaxError.Msg, "unexpected EOF")
}
