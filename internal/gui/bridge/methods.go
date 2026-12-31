package bridge

// register wires up every method renderers may call.
func (b *Bridge) register() {
	b.on("rpc", b.rpcUnary)
	b.onStream("rpcStream", b.rpcStream)
	b.onStream("pty.attach", b.ptyAttach)
	b.onStream("pty.local", b.ptyLocal)
	b.on("desktop.clipboard", b.desktopClipboard)
	b.registerSessions()
	b.registerTmux()
	b.registerCodeServer()
	b.registerFiles()
	b.registerAutomation()
	b.registerWorkflowFiles()
	b.registerSystem()
	b.registerPlugins()
	b.registerRegistries()
}
