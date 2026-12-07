package lazyregexp

import (
	"regexp"
	"sync"
)

// Regexp compiles Expr on first use rather than during package initialization.
// Package-level patterns declared as &lazyregexp.Regexp{Expr: `...`} live in
// static data with zero init-time allocations.
type Regexp struct {
	Expr string
	once sync.Once
	re   *regexp.Regexp
}

// Regexp returns the compiled *regexp.Regexp, compiling Expr once on first use.
func (r *Regexp) Regexp() *regexp.Regexp {
	r.once.Do(func() {
		r.re = regexp.MustCompile(r.Expr)
	})
	return r.re
}

func (r *Regexp) MatchString(s string) bool {
	return r.Regexp().MatchString(s)
}

func (r *Regexp) Match(b []byte) bool {
	return r.Regexp().Match(b)
}

func (r *Regexp) FindSubmatch(b []byte) [][]byte {
	return r.Regexp().FindSubmatch(b)
}

func (r *Regexp) FindString(s string) string {
	return r.Regexp().FindString(s)
}

func (r *Regexp) FindStringIndex(s string) []int {
	return r.Regexp().FindStringIndex(s)
}

func (r *Regexp) FindStringSubmatch(s string) []string {
	return r.Regexp().FindStringSubmatch(s)
}

func (r *Regexp) FindStringSubmatchIndex(s string) []int {
	return r.Regexp().FindStringSubmatchIndex(s)
}

func (r *Regexp) FindAllString(s string, n int) []string {
	return r.Regexp().FindAllString(s, n)
}

func (r *Regexp) FindAllStringIndex(s string, n int) [][]int {
	return r.Regexp().FindAllStringIndex(s, n)
}

func (r *Regexp) FindAllStringSubmatch(s string, n int) [][]string {
	return r.Regexp().FindAllStringSubmatch(s, n)
}

func (r *Regexp) FindAllStringSubmatchIndex(s string, n int) [][]int {
	return r.Regexp().FindAllStringSubmatchIndex(s, n)
}

func (r *Regexp) ReplaceAllString(src, repl string) string {
	return r.Regexp().ReplaceAllString(src, repl)
}

func (r *Regexp) ReplaceAllStringFunc(src string, repl func(string) string) string {
	return r.Regexp().ReplaceAllStringFunc(src, repl)
}

func (r *Regexp) Split(s string, n int) []string {
	return r.Regexp().Split(s, n)
}
