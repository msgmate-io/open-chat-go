package githublinks

// AcceptHeaderForProvider returns the Accept header a forge expects on its REST
// API. GitHub wants the vendor media type, Gitea/Forgejo answers plain JSON and
// rejects/ignores GitHub's vendor type, so the header follows the forge the
// request is addressed to (ci#1207).
func AcceptHeaderForProvider(provider string) string {
	if ProviderForgejoFor(provider) {
		return "application/json"
	}
	return "application/vnd.github+json"
}

// AcceptHeaderForRepo resolves the Accept header for one repository reference,
// mirroring AuthSchemeForRepo.
func AcceptHeaderForRepo(repo string) string {
	return AcceptHeaderForProvider(ProviderForRepo(repo))
}

// AcceptHeaderForEndpoint resolves the Accept header for one REST endpoint, so a
// split deployment (tickets on github.com, code on git.msgmate.io) sends the
// right content negotiation to each host.
func AcceptHeaderForEndpoint(endpoint string) string {
	if endpoint == "" {
		return AcceptHeaderForProvider(Provider())
	}
	return AcceptHeaderForProvider(ProviderForEndpoint(endpoint))
}
