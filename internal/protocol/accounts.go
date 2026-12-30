package protocol

import (
	"fmt"
	"net/url"

	"github.com/QiuXiaoye1112/xrayctl/internal/jsonx"
)

func AccountShareLinks(scheme string, settings map[string]any, ctx *ShareContext) (bool, string, []ShareEntry, error) {
	raw := jsonx.Slice(settings, "accounts")
	if len(raw) == 0 {
		raw = jsonx.Slice(settings, "users")
	}
	endpoint := fmt.Sprintf("%s:%d", ctx.URIHost, ctx.SharePort)
	var entries []ShareEntry
	for _, item := range raw {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		user := jsonx.String(m, "user")
		pass := jsonx.String(m, "pass")
		if ctx.Filter != "" && user != ctx.Filter {
			continue
		}
		uri := fmt.Sprintf("%s://%s:%s@%s#%s",
			scheme, url.QueryEscape(user), url.QueryEscape(pass), endpoint, url.PathEscape(ctx.Tag+"-"+user))
		entries = append(entries, ShareEntry{Label: user, URI: uri})
	}
	return true, scheme, entries, nil
}
