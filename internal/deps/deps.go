// Package deps keeps the module's dependencies until the code that imports them lands; remove it then.
package deps

import (
	_ "github.com/golang-jwt/jwt/v5"
	_ "github.com/modelcontextprotocol/go-sdk/mcp"
	_ "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
	_ "golang.org/x/sync/singleflight"
)
