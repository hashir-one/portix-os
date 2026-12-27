package api

import (
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/Muhammedhashirm009/portix/internal/auth"
	"github.com/Muhammedhashirm009/portix/internal/config"
)

// AuthMiddleware validates JWT tokens on protected routes
func AuthMiddleware(cfg *config.Config) gin.HandlerFunc {
	return func(c *gin.Context) {
		// Get token from cookie first, then Authorization header
		tokenStr := ""

		// Try cookie
		if cookie, err := c.Cookie("portix_token"); err == nil {
			tokenStr = cookie
		}

		// Try Authorization header
		if tokenStr == "" {
			authHeader := c.GetHeader("Authorization")
			if strings.HasPrefix(authHeader, "Bearer ") {
				tokenStr = strings.TrimPrefix(authHeader, "Bearer ")
			}
		}

		// Try query param (needed for WebSocket connections)
		if tokenStr == "" {
			if qToken := c.Query("token"); qToken != "" {
				tokenStr = qToken
			}
		}

		if tokenStr == "" {
			// Check if this is an API request or page request
			if strings.HasPrefix(c.Request.URL.Path, "/api/") {
				c.JSON(http.StatusUnauthorized, gin.H{"error": "authentication required"})
			} else {
				c.Redirect(http.StatusFound, "/login")
			}
			c.Abort()
			return
		}

		claims, err := auth.ValidateToken(tokenStr, cfg.JWTSecret)
		if err != nil {
			if strings.HasPrefix(c.Request.URL.Path, "/api/") {
				c.JSON(http.StatusUnauthorized, gin.H{"error": "invalid or expired token"})
			} else {
				c.Redirect(http.StatusFound, "/login")
			}
			c.Abort()
			return
		}

		// Store user info in context
		c.Set("user_id", claims.UserID)
		c.Set("username", claims.Username)
		c.Set("is_admin", claims.IsAdmin)
		c.Next()
	}
}

// SetupCheckMiddleware redirects to setup if not configured
func SetupCheckMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		// Skip for setup, login, and static routes
		path := c.Request.URL.Path
		if path == "/setup" || path == "/api/setup" || path == "/favicon.ico" || strings.HasPrefix(path, "/static/") {
			c.Next()
			return
		}

		// Check if setup is complete
		cfg := config.Get()
		if cfg.JWTSecret == "" {
			if strings.HasPrefix(path, "/api/") {
				c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "error": "setup required"})
			} else {
				c.Redirect(http.StatusFound, "/setup")
			}
			c.Abort()
			return
		}

		c.Next()
	}
}

// RateLimitMiddleware basic rate limiting for login attempts
func RateLimitMiddleware() gin.HandlerFunc {
	type attempt struct {
		count    int
		lastTime int64
	}
	var mu sync.Mutex
	attempts := make(map[string]*attempt)

	// Cleanup goroutine — remove stale entries every 5 minutes
	go func() {
		for {
			time.Sleep(5 * time.Minute)
			mu.Lock()
			now := time.Now().Unix()
			for ip, a := range attempts {
				if now-a.lastTime > 900 {
					delete(attempts, ip)
				}
			}
			// Cap total size
			if len(attempts) > 10000 {
				attempts = make(map[string]*attempt)
			}
			mu.Unlock()
		}
	}()

	return func(c *gin.Context) {
		if c.Request.URL.Path != "/api/auth/login" || c.Request.Method != "POST" {
			c.Next()
			return
		}

		ip := clientIPForRateLimit(c)
		mu.Lock()
		a, exists := attempts[ip]
		now := time.Now().Unix()

		if !exists {
			attempts[ip] = &attempt{count: 0, lastTime: now}
			mu.Unlock()
			c.Next()
			// Only count failed attempts
			if c.Writer.Status() == http.StatusUnauthorized {
				mu.Lock()
				if a, ok := attempts[ip]; ok {
					a.count++
					a.lastTime = now
				}
				mu.Unlock()
			}
			return
		}

		// Reset after 15 minutes
		if now-a.lastTime > 900 {
			a.count = 0
			a.lastTime = now
		}

		if a.count >= 10 {
			mu.Unlock()
			c.JSON(http.StatusTooManyRequests, gin.H{"error": "too many failed login attempts, try again later"})
			c.Abort()
			return
		}
		mu.Unlock()

		c.Next()

		// Only count failed attempts
		if c.Writer.Status() == http.StatusUnauthorized {
			mu.Lock()
			if a, ok := attempts[ip]; ok {
				a.count++
				a.lastTime = now
			}
			mu.Unlock()
		}
	}
}

func clientIPForRateLimit(c *gin.Context) string {
	remoteHost, _, err := net.SplitHostPort(c.Request.RemoteAddr)
	if err != nil {
		remoteHost = c.Request.RemoteAddr
	}
	if parsed := net.ParseIP(remoteHost); parsed != nil && parsed.IsLoopback() {
		if cfIP := strings.TrimSpace(c.GetHeader("CF-Connecting-IP")); cfIP != "" {
			return cfIP
		}
	}
	return c.ClientIP()
}
