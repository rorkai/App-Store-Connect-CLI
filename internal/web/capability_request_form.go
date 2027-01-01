package web

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"iter"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/asc"
	"github.com/rudrankriyam/App-Store-Connect-CLI/internal/lazyregexp"
)

const (
	capabilityRequestFormID    = "contactForm"
	capabilityRequestTeamField = "contact_team_id"
	capabilityRequestToken     = "token"
)

// capabilityRequestAccount names the controls that differ per account or page
// load. Their values are never shown and are not part of a form's version.
var capabilityRequestAccount = []string{"contact_name", "contact_email", capabilityRequestTeamField, capabilityRequestToken}

// capabilityRequestScripted lists the forms whose page script adds answers of
// its own. Without them Apple would receive a different request than the page
// sends, so asc shows these forms but does not send them.
var capabilityRequestScripted = map[string]string{
	"default-browser-entitlement":      "Apple's page looks up the Bundle ID and can add a hidden answer to this request; fill it in on Apple's page.",
	"web-browser-engine":               "Apple's page looks up the Bundle ID and adds hidden answers to this request; fill it in on Apple's page.",
	"sirikit-media-intent-for-homepod": "Apple's page adds questions for each further team to this request; fill it in on Apple's page.",
}

// capabilityRequestControl is one form control in document order.
type capabilityRequestControl struct {
	node  *html.Node
	kind  string // hidden, readonly, submit or a field type
	name  string
	value string // value attribute or text
	// selected holds the options an untouched select sends.
	selected []string
}

// capabilityRequestPage is a parsed request form with what is needed to send it.
type capabilityRequestPage struct {
	form     asc.WebCapabilityRequestForm
	controls []capabilityRequestControl
	teams    []developerPortalTeam
	// visible holds the text shown on the page, to tell new messages from it.
	visible map[string]bool
	// markedFields and markedTexts hold what the page marks like an error
	// before anything is sent.
	markedFields map[string]bool
	markedTexts  map[string]bool
}

type capabilityRequestBlock struct {
	text    string
	heading bool
	item    bool // a list item
	// paragraph is the <p> element the text comes from, if any.
	paragraph *html.Node
	// group is the control group found here instead of text.
	group *html.Node
	used  bool
}

// parseCapabilityRequestHTML reads bytes that are not UTF-8 as U+FFFD, as a
// browser does.
func parseCapabilityRequestHTML(body []byte) (*html.Node, error) {
	return html.Parse(bytes.NewReader(bytes.ToValidUTF8(body, []byte("\uFFFD"))))
}

func parseCapabilityRequestPage(slug, pageURL string, body []byte) (*capabilityRequestPage, error) {
	document, err := parseCapabilityRequestHTML(body)
	if err != nil {
		return nil, fmt.Errorf("failed to parse Apple's request form: %w", err)
	}
	form := findCapabilityRequestForm(document)
	if form == nil {
		return nil, fmt.Errorf("apple's page has no request form; its layout may have changed")
	}
	base, err := url.Parse(pageURL)
	if err != nil {
		return nil, fmt.Errorf("invalid request form URL: %w", err)
	}
	page := &capabilityRequestPage{visible: map[string]bool{}, markedFields: map[string]bool{}, markedTexts: map[string]bool{}}
	for node := range htmlLiveNodes(document) {
		if htmlMarkedAsError(node) {
			page.markedFields[htmlAttr(node, "name")] = true
			if !htmlInHidden(node) {
				page.markedTexts[htmlText(node, base, htmlHidden)] = true
			}
		}
	}
	for _, block := range htmlBlocks(htmlMain(document), base, htmlHidden) {
		page.visible[block.text] = true
	}
	page.form = asc.WebCapabilityRequestForm{
		Form: slug, URL: pageURL, Title: capabilityRequestTitle(document),
		Unsupported: capabilityRequestScripted[slug],
		Fields:      []asc.WebCapabilityRequestField{}, Text: []string{},
	}
	page.collectControls(form)
	if !slices.ContainsFunc(page.controls, func(control capabilityRequestControl) bool { return control.name == capabilityRequestToken }) ||
		!slices.ContainsFunc(page.controls, func(control capabilityRequestControl) bool { return control.name == capabilityRequestTeamField }) {
		return nil, fmt.Errorf("apple's request form has no token or team; its layout may have changed")
	}
	listed := page.collectFields(form, base)
	if page.form.Unsupported == "" {
		page.form.Unsupported = page.unsupported(document, form, base, listed)
	}

	// The version also covers what is sent without being a question and the
	// text of every button.
	var fixed [][]string
	for _, control := range page.controls {
		if control.kind == "submit" {
			fixed = append(fixed, []string{control.kind, control.name, control.value, submitLabel(control)})
		} else if control.name != "" && isAccountControl(control) && !slices.Contains(capabilityRequestAccount, control.name) {
			fixed = append(fixed, []string{control.kind, control.name, control.value})
		}
	}
	before, after := capabilityRequestSurroundings(document, form, base)
	shown := slices.Concat(before, page.form.Text, after)
	private := page.accountText()
	for index, text := range page.form.Text {
		page.form.Text[index] = private(text)
	}
	var stable []string
	for _, text := range slices.Concat(before, after) {
		if text = private(text); !capabilityRequestDate.MatchString(text) {
			stable = append(stable, capabilityRequestPerLoad.ReplaceAllString(text, ""))
		}
	}
	encoded, err := json.Marshal([]any{page.form, fixed, stable})
	if err != nil {
		return nil, fmt.Errorf("failed to encode Apple's request form: %w", err)
	}
	sum := sha256.Sum256(encoded)
	page.form.Version = hex.EncodeToString(sum[:])
	// A team's name can be a common word or the party that agrees to the terms,
	// so the terms keep it. The version above does not depend on it.
	personal := page.personalText()
	for index, text := range shown {
		shown[index] = personal(text)
	}
	page.form.Text = shown
	return page, nil
}

// Text around the form can hold the time of the page load, which is shown but
// is not part of the version. A date within a sentence can be a term and is.
var (
	capabilityRequestDate    = &lazyregexp.Regexp{Expr: `(?i)^((today|date|current date|as of)( is)?:? )?([a-z]{3,9}\.? \d{1,2},? \d{4}|\d{1,2} [a-z]{3,9}\.? \d{4}|\d{4}-\d{2}-\d{2}|\d{1,2}/\d{1,2}/\d{2,4})\.?$`}
	capabilityRequestPerLoad = &lazyregexp.Regexp{Expr: `(?i)\b(\d{1,2}:\d{2}(:\d{2})?|[0-9a-f]{16,}|[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12})\b`}
)

// capabilityRequestSurroundings returns the visible text of the page's main
// content before and after the form, without navigation and footer.
func capabilityRequestSurroundings(document, form *html.Node, base *url.URL) (before, after []string) {
	skip := func(node *html.Node) bool {
		role := htmlAttr(node, "role")
		return htmlHidden(node) || node.DataAtom == atom.Footer || role == "navigation" || role == "contentinfo"
	}
	passed := false
	for _, block := range htmlBlocksWithGroups(htmlMain(document), base, skip, map[*html.Node][]capabilityRequestControl{form: nil}) {
		switch {
		case block.group != nil:
			passed = true
		case passed:
			after = append(after, block.text)
		default:
			before = append(before, block.text)
		}
	}
	return before, after
}

// accountText returns a function that takes the account's details, the names of
// its teams included, out of a text.
func (page *capabilityRequestPage) accountText() func(string) string {
	var names []string
	for _, team := range page.teams {
		names = append(names, team.Name)
	}
	return page.personalText(names...)
}

// personalText returns a function that takes the person's details, the team IDs
// and the further values out of a text.
func (page *capabilityRequestPage) personalText(further ...string) func(string) string {
	var values []string
	for _, control := range page.controls {
		if slices.Contains(capabilityRequestAccount, control.name) && control.value != "" {
			values = append(values, regexp.QuoteMeta(control.value))
		}
	}
	for _, team := range page.teams {
		values = append(values, regexp.QuoteMeta(team.TeamID))
	}
	for _, value := range further {
		if value != "" {
			values = append(values, regexp.QuoteMeta(value))
		}
	}
	if len(values) == 0 {
		return func(text string) string { return text }
	}
	details := regexp.MustCompile(`(^|[^\pL\pN])(?:` + strings.Join(values, "|") + `)($|[^\pL\pN])`)
	return func(text string) string { return details.ReplaceAllString(text, "${1}[account]${2}") }
}

// unsupported says why asc would not send what a browser sends for this form,
// or returns "".
func (page *capabilityRequestPage) unsupported(document, form *html.Node, base *url.URL, listed map[*html.Node]bool) string {
	var submits []capabilityRequestControl
	otherTarget := false
	for _, control := range page.controls {
		if control.kind != "submit" {
			continue
		}
		submits = append(submits, control)
		for _, name := range []string{"formaction", "formmethod", "formenctype"} {
			_, set := htmlAttrValue(control.node, name)
			otherTarget = otherTarget || set
		}
	}
	target, err := base.Parse(strings.TrimSpace(htmlAttr(form, "action")))
	switch {
	case len(submits) == 0:
		return "Apple's page has no button that can send this form; see its text for the reason."
	case otherTarget || err != nil || target.String() != base.String() ||
		!strings.EqualFold(htmlAttr(form, "method"), "post") || !strings.EqualFold(htmlAttr(form, "enctype"), "multipart/form-data"):
		return "Apple's page sends this form in another way than asc does; fill it in on Apple's page."
	case len(submits) > 1 && slices.ContainsFunc(submits, func(control capabilityRequestControl) bool { return control.name != "" }):
		return "Apple's page has several buttons that send this form; fill it in on Apple's page."
	}

	kinds := map[string]string{}
	for _, control := range page.controls {
		if slices.Contains(capabilityRequestAccount, control.name) && control.kind != "hidden" {
			expected := "readonly" // the name and the email address
			switch control.name {
			case capabilityRequestTeamField:
				expected = "select"
			case capabilityRequestToken:
				expected = "hidden"
			}
			if control.kind != expected {
				return fmt.Sprintf("Apple's form has %q as an unexpected kind of input; fill it in on Apple's page.", control.name)
			}
		}
		if control.name == "" || control.kind == "hidden" || control.kind == "submit" || slices.Contains(capabilityRequestAccount, control.name) {
			continue
		}
		if !listed[control.node] {
			return fmt.Sprintf("Apple's form also sends %q, which asc cannot show; fill it in on Apple's page.", control.name)
		}
		if kind, seen := kinds[control.name]; seen && (kind != control.kind || (kind != "radio" && kind != "checkbox")) {
			return fmt.Sprintf("Apple's form asks for %q more than once; fill it in on Apple's page.", control.name)
		}
		kinds[control.name] = control.kind
	}
	fields := map[string]bool{}
	for _, field := range page.form.Fields {
		if fields[field.Name] {
			return fmt.Sprintf("Apple's form spreads the options of %q over several questions; fill it in on Apple's page.", field.Name)
		}
		fields[field.Name] = true
	}
	// A form attribute ties a control to a form it is not inside of.
	for node := range htmlLiveNodes(document) {
		switch node.DataAtom {
		case atom.Input, atom.Button, atom.Select, atom.Textarea:
			if owner, set := htmlAttrValue(node, "form"); set && (owner == capabilityRequestFormID) != htmlInside(node, form) {
				return "Apple's form has inputs outside of it; fill it in on Apple's page."
			}
		}
	}
	return ""
}

// submitLabel returns the text on a button that sends the form.
func submitLabel(control capabilityRequestControl) string {
	text := control.value
	if control.node.DataAtom == atom.Button {
		text = htmlRawText(control.node)
	}
	return strings.Join(strings.Fields(text), " ")
}

func findCapabilityRequestForm(document *html.Node) *html.Node {
	for node := range htmlLiveNodes(document) {
		if node.DataAtom == atom.Form && htmlAttr(node, "id") == capabilityRequestFormID {
			return node
		}
	}
	return nil
}

func capabilityRequestTitle(document *html.Node) string {
	for node := range document.Descendants() {
		if node.DataAtom == atom.Title && node.Namespace == "" {
			title := htmlText(node, nil, nil)
			title = strings.TrimSuffix(title, " - Apple Developer")
			return strings.TrimSuffix(title, " - Contact Us")
		}
	}
	return ""
}

func (page *capabilityRequestPage) collectControls(form *html.Node) {
	for node := range htmlLiveNodes(form) {
		control := capabilityRequestControl{node: node, name: htmlAttr(node, "name"), value: htmlAttr(node, "value")}
		_, readonly := htmlAttrValue(node, "readonly")
		switch node.DataAtom {
		case atom.Input, atom.Button:
			kind := strings.ToLower(htmlAttr(node, "type"))
			if node.DataAtom == atom.Button && kind == "" {
				kind = "submit"
			}
			switch kind {
			case "hidden", "submit", "radio", "checkbox", "file", "email", "tel", "url":
				control.kind = kind
			case "button", "reset", "image":
				continue
			default:
				control.kind = "text"
			}
			if control.kind == "text" && htmlAttr(node, "data-rule-url") == "true" {
				control.kind = "url"
			}
			if _, set := htmlAttrValue(node, "value"); !set && (kind == "radio" || kind == "checkbox") {
				control.value = "on"
			}
			if readonly && control.kind != "hidden" {
				control.kind = "readonly"
			}
		case atom.Textarea:
			control.kind = "textarea"
			control.value = htmlRawText(node)
			if readonly {
				control.kind = "readonly"
			}
		case atom.Select:
			control.kind = "select"
			control.selected = selectedHTMLOptions(node)
		default:
			continue
		}
		if _, disabled := htmlAttrValue(node, "disabled"); disabled {
			continue
		}
		if control.kind == "submit" && page.form.SubmitLabel == "" {
			page.form.SubmitLabel = submitLabel(control)
		}
		page.controls = append(page.controls, control)
		if control.name == capabilityRequestTeamField {
			page.collectTeams(control, form)
		}
	}
}

// collectTeams reads the teams the form can be sent for: several in a select,
// or one in a hidden input next to its read-only "Name - ID" text.
func (page *capabilityRequestPage) collectTeams(control capabilityRequestControl, form *html.Node) {
	add := func(id, label string) {
		if id = strings.TrimSpace(id); id != "" {
			page.teams = append(page.teams, developerPortalTeam{TeamID: id, Name: strings.TrimSpace(strings.TrimSuffix(label, " - "+id))})
		}
	}
	if control.kind == "select" {
		for _, option := range htmlOptions(control.node) {
			add(option.Value, option.Label)
		}
		return
	}
	label := ""
	for node := range capabilityRequestGroup(control.node, form).Descendants() {
		if node.DataAtom == atom.Input && htmlAttr(node, "name") == "" {
			label = htmlAttr(node, "value")
		}
	}
	add(control.value, label)
}

// isAccountControl reports controls that carry the account and not an answer.
func isAccountControl(control capabilityRequestControl) bool {
	return control.kind == "hidden" || control.kind == "readonly" || control.kind == "submit" ||
		control.name == "" || slices.Contains(capabilityRequestAccount, control.name)
}

// capabilityRequestGroup returns the outermost label around a control. Apple
// wraps each question in one, with a further label around every radio button
// and checkbox.
func capabilityRequestGroup(control, form *html.Node) *html.Node {
	group := control
	for node := control.Parent; node != nil && node != form; node = node.Parent {
		if node.DataAtom == atom.Label {
			group = node
		}
	}
	return group
}

// collectFields walks the form in reading order. A question's label is inside
// its group or, on many forms, the paragraph right before it. It returns the
// controls that a field stands for.
func (page *capabilityRequestPage) collectFields(form *html.Node, base *url.URL) map[*html.Node]bool {
	listed := map[*html.Node]bool{}
	groups := map[*html.Node][]capabilityRequestControl{}
	for _, control := range page.controls {
		if control.kind != "submit" {
			group := capabilityRequestGroup(control.node, form)
			groups[group] = append(groups[group], control)
		}
	}
	blocks := htmlBlocksWithGroups(form, base, nil, groups)

	section, headings := "", 0
	previousLabel := ""
	for index := range blocks {
		block := &blocks[index]
		if block.group == nil {
			if block.heading {
				// The first heading names the form, not a section of it.
				if headings++; headings > 1 {
					section = block.text
				}
			}
			continue
		}
		var before *capabilityRequestBlock
		if index > 0 && blocks[index-1].group == nil && !blocks[index-1].used {
			before = &blocks[index-1]
		}
		controls := groups[block.group]
		if !slices.ContainsFunc(controls, func(control capabilityRequestControl) bool { return !isAccountControl(control) }) {
			// "Name", "Email" and the like belong to the account and not to the text.
			shown := slices.ContainsFunc(controls, func(control capabilityRequestControl) bool { return control.kind != "hidden" })
			label, _ := capabilityRequestGroupText(block.group, controls, base)
			if shown && label == "" && before != nil && !before.heading {
				before.used = true
			}
			continue
		}
		for _, control := range controls {
			if !isAccountControl(control) {
				listed[control.node] = true
			}
		}
		label, help := capabilityRequestGroupText(block.group, controls, base)
		names := capabilityRequestFieldNames(controls)
		for _, name := range names {
			field := capabilityRequestField(name, controls, base)
			field.Section = section
			own, ownHelp := label, help
			// A checkbox that states what it confirms needs no question before it.
			if len(field.Options) == 1 && len(strings.Fields(field.Options[0].Label)) > 3 && (label == "" || len(names) > 1) {
				own = field.Options[0].Label
				if label != "" {
					ownHelp = append([]string{label}, help...)
				}
			}
			switch {
			case own != "":
			case before != nil:
				var list []string
				own, list = capabilityRequestQuestion(blocks[:index])
				ownHelp = append(list, help...)
			case index > 0 && blocks[index-1].group != nil:
				// Further controls for the same question, such as more screenshots.
				own = previousLabel
			}
			if previousLabel = own; own == "" {
				own = name
			}
			field.Label, field.Help = own, strings.Join(ownHelp, "\n")
			page.form.Fields = append(page.form.Fields, field)
		}
	}
	for _, block := range blocks {
		if block.group == nil && !block.used {
			text := block.text
			if isConditionalMessage(block, base) {
				text = "Shown for some answers: " + text
			}
			page.form.Text = append(page.form.Text, text)
		}
	}
	return listed
}

// isConditionalMessage reports a lone paragraph that starts hidden, such as
// "Your app is not eligible". Terms also start hidden on some forms, but in a
// section of many paragraphs, and apply to every answer.
func isConditionalMessage(block capabilityRequestBlock, base *url.URL) bool {
	if block.paragraph == nil {
		return false
	}
	parent := block.paragraph.Parent
	return htmlHidden(block.paragraph) || (htmlHidden(parent) && htmlText(parent, base, nil) == block.text)
}

// capabilityRequestQuestion takes the question that ends blocks: a paragraph,
// a heading, or a paragraph with the list it introduces.
func capabilityRequestQuestion(blocks []capabilityRequestBlock) (string, []string) {
	last := len(blocks) - 1
	first := last
	for first > 0 && blocks[first].item && blocks[first-1].group == nil {
		first--
	}
	if blocks[first].heading {
		first = last
	}
	var list []string
	for index := first; index <= last; index++ {
		blocks[index].used = !blocks[index].heading
		if index > first {
			list = append(list, blocks[index].text)
		}
	}
	return blocks[first].text, list
}

func capabilityRequestFieldNames(controls []capabilityRequestControl) []string {
	var names []string
	for _, control := range controls {
		if !isAccountControl(control) && !slices.Contains(names, control.name) {
			names = append(names, control.name)
		}
	}
	return names
}

// capabilityRequestGroupText returns the label inside a control group and its
// other text, without the labels of single options.
func capabilityRequestGroupText(group *html.Node, controls []capabilityRequestControl, base *url.URL) (string, []string) {
	marks := map[*html.Node][]capabilityRequestControl{}
	optionGroup := false
	for _, control := range controls {
		mark := control.node
		if control.kind == "radio" || control.kind == "checkbox" {
			if mark = htmlClosestLabel(control.node); mark == nil || mark == group {
				// The group is the label of its only option.
				mark, optionGroup = control.node, true
			}
		}
		marks[mark] = nil
	}
	var labels, before, help []string
	for node := range group.Descendants() {
		switch {
		case htmlHasClass(node, "label"):
			labels = append(labels, htmlText(node, base, nil))
		case optionGroup && htmlHasClass(node, "instruction"):
			help = append(help, htmlText(node, base, nil))
		}
	}
	if optionGroup {
		return strings.Join(labels, " "), help
	}
	seen := false
	for _, block := range htmlBlocksWithGroups(group, base, func(node *html.Node) bool { return htmlHasClass(node, "label") }, marks) {
		switch {
		case block.group != nil:
			seen = true
		case seen:
			help = append(help, block.text)
		default:
			before = append(before, block.text)
		}
	}
	if len(labels) == 0 && len(before) > 0 {
		labels, before = before[:1], before[1:]
	}
	return strings.Join(labels, " "), append(before, help...)
}

func capabilityRequestField(name string, controls []capabilityRequestControl, base *url.URL) asc.WebCapabilityRequestField {
	controls = slices.DeleteFunc(slices.Clone(controls), func(control capabilityRequestControl) bool {
		return control.name != name || isAccountControl(control)
	})
	first := controls[0]
	field := asc.WebCapabilityRequestField{Name: name, Type: first.kind, Conditional: htmlInHidden(first.node)}
	for _, control := range controls {
		if _, required := htmlAttrValue(control.node, "required"); required {
			field.Required = true
		}
		if control.kind != "radio" && control.kind != "checkbox" {
			continue
		}
		option := asc.WebCapabilityRequestOption{Value: control.value, Label: control.value}
		if label := htmlClosestLabel(control.node); label != nil {
			if text := htmlText(label, base, func(node *html.Node) bool {
				return htmlHasClass(node, "label") || htmlHasClass(node, "instruction")
			}); text != "" {
				option.Label = text
			}
		}
		field.Options = append(field.Options, option)
		if _, checked := htmlAttrValue(control.node, "checked"); checked {
			field.Default = append(field.Default, control.value)
		}
	}
	switch first.kind {
	case "select":
		_, field.Multiple = htmlAttrValue(first.node, "multiple")
		for _, option := range htmlOptions(first.node) {
			if option.Value != "" {
				field.Options = append(field.Options, option)
			}
		}
		for _, value := range first.selected {
			if value != "" {
				field.Default = append(field.Default, value)
			}
		}
	case "checkbox":
		field.Multiple = len(field.Options) > 1 || strings.HasSuffix(name, "[]")
	case "file":
		field.Accept, field.MaxBytes = capabilityRequestFileRules(first.node)
	case "radio":
	default:
		if first.value != "" {
			field.Default = []string{first.value}
		}
		if limit, err := strconv.Atoi(htmlAttr(first.node, "maxlength")); err == nil && limit > 0 {
			field.MaxLength = limit
		}
	}
	return field
}

func htmlAttrValue(node *html.Node, name string) (string, bool) {
	for _, attribute := range node.Attr {
		if attribute.Namespace == "" && attribute.Key == name {
			return attribute.Val, true
		}
	}
	return "", false
}

func htmlAttr(node *html.Node, name string) string {
	value, _ := htmlAttrValue(node, name)
	return value
}

func htmlHasClass(node *html.Node, class string) bool {
	return node.Type == html.ElementNode && slices.Contains(strings.Fields(htmlAttr(node, "class")), class)
}

func htmlHidden(node *html.Node) bool {
	_, hidden := htmlAttrValue(node, "hidden")
	return hidden || htmlHasClass(node, "hidden")
}

func htmlInHidden(node *html.Node) bool {
	for ; node != nil; node = node.Parent {
		if htmlHidden(node) {
			return true
		}
	}
	return false
}

func htmlInside(node, ancestor *html.Node) bool {
	for ; node != nil; node = node.Parent {
		if node == ancestor {
			return true
		}
	}
	return false
}

// htmlLiveNodes yields the nodes below root in document order without the
// content of templates, which is not part of the page.
func htmlLiveNodes(root *html.Node) iter.Seq[*html.Node] {
	return func(yield func(*html.Node) bool) {
		var walk func(*html.Node) bool
		walk = func(node *html.Node) bool {
			for child := range node.ChildNodes() {
				if !yield(child) || (child.DataAtom != atom.Template && !walk(child)) {
					return false
				}
			}
			return true
		}
		walk(root)
	}
}

func htmlClosestLabel(node *html.Node) *html.Node {
	for node = node.Parent; node != nil; node = node.Parent {
		if node.DataAtom == atom.Label {
			return node
		}
	}
	return nil
}

func htmlMain(document *html.Node) *html.Node {
	for node := range document.Descendants() {
		if node.DataAtom == atom.Main {
			return node
		}
	}
	return document
}

func htmlRawText(node *html.Node) string {
	var text strings.Builder
	for child := range node.Descendants() {
		if child.Type == html.TextNode {
			text.WriteString(child.Data)
		}
	}
	return text.String()
}

// htmlOptions returns the options of a select that a browser lets one choose.
func htmlOptions(node *html.Node) []asc.WebCapabilityRequestOption {
	var options []asc.WebCapabilityRequestOption
	for child := range node.Descendants() {
		if child.DataAtom == atom.Option && !htmlOptionDisabled(child) {
			options = append(options, htmlOption(child))
		}
	}
	return options
}

func htmlOption(node *html.Node) asc.WebCapabilityRequestOption {
	label := strings.Join(strings.Fields(htmlRawText(node)), " ")
	value, set := htmlAttrValue(node, "value")
	if !set {
		value = label
	}
	return asc.WebCapabilityRequestOption{Value: value, Label: label}
}

func htmlOptionDisabled(node *html.Node) bool {
	_, disabled := htmlAttrValue(node, "disabled")
	if parent := node.Parent; !disabled && parent != nil && parent.DataAtom == atom.Optgroup {
		_, disabled = htmlAttrValue(parent, "disabled")
	}
	return disabled
}

// selectedHTMLOptions returns what a browser sends for an untouched select. A
// selected option that is disabled, such as "Select", sends nothing.
func selectedHTMLOptions(node *html.Node) []string {
	_, multiple := htmlAttrValue(node, "multiple")
	var selected []string
	chosen := false
	for child := range node.Descendants() {
		if _, set := htmlAttrValue(child, "selected"); child.DataAtom != atom.Option || !set {
			continue
		}
		if chosen = true; !multiple {
			selected = nil // the last one wins
		}
		if !htmlOptionDisabled(child) {
			selected = append(selected, htmlOption(child).Value)
		}
	}
	if options := htmlOptions(node); !chosen && !multiple && len(options) > 0 {
		return []string{options[0].Value}
	}
	return selected
}

// htmlText returns all text of a node on one line, without skipped elements.
func htmlText(node *html.Node, base *url.URL, skip func(*html.Node) bool) string {
	blocks := htmlBlocks(node, base, skip)
	texts := make([]string, 0, len(blocks))
	for _, block := range blocks {
		texts = append(texts, block.text)
	}
	return strings.Join(texts, " ")
}

// htmlBlocks returns the text of a node in reading order, one entry for each
// paragraph, heading or list item. Links keep their address.
func htmlBlocks(root *html.Node, base *url.URL, skip func(*html.Node) bool) []capabilityRequestBlock {
	return htmlBlocksWithGroups(root, base, skip, nil)
}

func htmlBlocksWithGroups(root *html.Node, base *url.URL, skip func(*html.Node) bool, groups map[*html.Node][]capabilityRequestControl) []capabilityRequestBlock {
	var blocks []capabilityRequestBlock
	var line strings.Builder
	var context capabilityRequestBlock // what the current text is part of
	flush := func() {
		if context.text = strings.Join(strings.Fields(line.String()), " "); context.text != "" {
			blocks = append(blocks, context)
		}
		line.Reset()
	}
	var walk func(*html.Node)
	walk = func(node *html.Node) {
		if node.Type == html.TextNode {
			line.WriteString(node.Data)
			return
		}
		if htmlHasClass(node, "button") {
			return
		}
		if node != root {
			if _, group := groups[node]; group {
				flush()
				blocks = append(blocks, capabilityRequestBlock{group: node})
				return
			}
			if skip != nil && node.Type == html.ElementNode && skip(node) {
				return
			}
		}
		block, isHeading := false, false
		switch node.DataAtom {
		case atom.Script, atom.Style, atom.Template, atom.Noscript, atom.Svg, atom.Nav, atom.Button, atom.Select, atom.Textarea, atom.Head:
			return
		case atom.Br:
			line.WriteString(" ")
			return
		case atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6:
			block, isHeading = true, true
		case atom.P, atom.Li, atom.Ul, atom.Ol, atom.Dl, atom.Dt, atom.Dd, atom.Div, atom.Section, atom.Fieldset, atom.Legend,
			atom.Label, atom.Table, atom.Tr, atom.Td, atom.Th, atom.Form, atom.Main, atom.Article, atom.Header, atom.Footer, atom.Blockquote:
			block = true
		}
		if block {
			flush()
			outer := context
			defer func() {
				flush()
				context = outer
			}()
			context.heading = isHeading
			context.item = outer.item || node.DataAtom == atom.Ul || node.DataAtom == atom.Ol
			context.paragraph = nil
			if node.DataAtom == atom.P {
				context.paragraph = node
			}
		}
		before := len(blocks)
		for child := range node.ChildNodes() {
			walk(child)
		}
		if node.DataAtom == atom.A && base != nil {
			if address := htmlLink(node, base); address != "" && !strings.Contains(htmlRawText(node), address) {
				// A block inside the link has already ended the line.
				if last := len(blocks) - 1; last >= before && blocks[last].group == nil && strings.TrimSpace(line.String()) == "" {
					blocks[last].text += " (" + address + ")"
				} else {
					line.WriteString(" (" + address + ")")
				}
			}
		}
	}
	walk(root)
	flush()
	return blocks
}

func htmlLink(node *html.Node, base *url.URL) string {
	href := strings.TrimSpace(htmlAttr(node, "href"))
	if href == "" || strings.HasPrefix(href, "#") {
		return ""
	}
	target, err := base.Parse(href)
	if err != nil {
		return ""
	}
	switch target.Scheme {
	case "http", "https", "mailto":
		return target.String()
	default:
		return ""
	}
}
