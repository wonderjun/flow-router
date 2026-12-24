package ports

import "context"

// accessTokenKey 是 ctx 中访问令牌的私有键类型，避免跨包键冲突。
type accessTokenKey struct{}

// WithAccessToken 把访问令牌放入 ctx。
//
// 端口方法不接收 token 参数：鉴权信息一律经 ctx 传递，端口的认证实现经
// AccessTokenFrom 读取；注入、刷新与登录态失效处理由 app/adapter 层负责。
func WithAccessToken(ctx context.Context, token string) context.Context {
	return context.WithValue(ctx, accessTokenKey{}, token)
}

// AccessTokenFrom 读取 ctx 中的访问令牌；未注入返回空串。
func AccessTokenFrom(ctx context.Context) string {
	token, _ := ctx.Value(accessTokenKey{}).(string)
	return token
}
