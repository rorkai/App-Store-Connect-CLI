package web

import (
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"testing"
)

func TestCloudKitConsoleJarSendsSignInCookieOnlyOverHTTPS(t *testing.T) {
	web, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	web.SetCookies(&url.URL{Scheme: "https", Host: "idmsa.apple.com", Path: "/"}, []*http.Cookie{{Name: "myacinfo", Value: "signin", Path: "/", Secure: true}})
	jar := CloudKitConsoleJar(web)
	for target, want := range map[string]int{
		"https://api.icloud.apple.com/setup":      1,
		"http://api.icloud.apple.com/setup":       0,
		"https://api.icloud.apple.com:8443/setup": 0,
		"https://evil.example.com/setup":          0,
	} {
		u, _ := url.Parse(target)
		if got := len(jar.Cookies(u)); got != want {
			t.Errorf("Cookies(%s) returned %d cookies, want %d", target, got, want)
		}
	}
}
