package server

// accountSummaryApplication 返回账号摘要用例。
func (server *Server) accountSummaryApplication() AccountSummaryPort {
	return server.applicationServiceSet().accountSummaries
}

// accountDeleteApplication 返回账号删除用例。
func (server *Server) accountDeleteApplication() AccountDeletePort {
	return server.applicationServiceSet().accountDelete
}

// loginAuditApplication 返回登录审计用例。
func (server *Server) loginAuditApplication() LoginAuditPort {
	return server.applicationServiceSet().loginAudit
}

// accountLoginApplication 返回 Cookie 与二维码登录用例 Port。
func (server *Server) accountLoginApplication() AccountLoginPort {
	return server.applicationServiceSet().accountLogin
}

// qrLoginApplication 返回二维码平台流程用例 Port。
func (server *Server) qrLoginApplication() QRLoginPort {
	return server.applicationServiceSet().qrLogin
}

// accountRuntimeApplication 返回账号运行时状态用例。
func (server *Server) accountRuntimeApplication() AccountRuntimePort {
	return server.applicationServiceSet().accountRuntime
}

// accountProxiesApplication 返回账号代理用例；未装配时为 nil。
func (server *Server) accountProxiesApplication() AccountProxiesPort {
	return server.applicationServiceSet().accountProxies
}
