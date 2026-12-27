package rest

import (
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

const (
	currentCookie = "__Host-blog-session"
	sessionPrefix = currentCookie + "-"
	pendingPrefix = "__Host-blog-pending-"
)

func pendingName(state string) string {
	return fmt.Sprintf("%s%x", pendingPrefix, sha256.Sum256([]byte(state)))
}

func writeCookie(c *gin.Context, name, value string, age int) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name: name, Value: value, Path: "/", MaxAge: age,
		Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode,
	})
}

// 固定名称只选择代次。迟到的 401 或退出响应不能清除新登录。
func currentSession(r *http.Request) *http.Cookie {
	generation, err := r.Cookie(currentCookie)
	if err != nil || generation.Value == "" {
		return nil
	}
	cookie, err := r.Cookie(sessionPrefix + generation.Value)
	if err != nil || cookie.Value == "" {
		return nil
	}
	return cookie
}

func clearSessions(c *gin.Context, includePending bool) {
	for _, cookie := range c.Request.Cookies() {
		if strings.HasPrefix(cookie.Name, sessionPrefix) || includePending && strings.HasPrefix(cookie.Name, pendingPrefix) {
			writeCookie(c, cookie.Name, "", -1)
		}
	}
}

func installSession(c *gin.Context, id string, maxAge int) {
	clearSessions(c, false)
	generation := rand.Text()
	writeCookie(c, currentCookie, generation, maxAge)
	writeCookie(c, sessionPrefix+generation, id, maxAge)
}
