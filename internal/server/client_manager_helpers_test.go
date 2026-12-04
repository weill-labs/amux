package server

func (m *clientManager) setClientsForTest(clients ...*clientConn) {
	m.clients = append([]*clientConn(nil), clients...)
}

func (m *clientManager) setSizeOwnerForTest(cc *clientConn) {
	m.sizeClient.Store(cc)
}
