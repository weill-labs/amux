package server

import (
	"net"
	"sync"

	"github.com/weill-labs/amux/internal/proto"
)

var (
	serverTestReaders sync.Map
	serverTestWriters sync.Map
)

func serverTestReader(conn net.Conn) *proto.Reader {
	if reader, ok := serverTestReaders.Load(conn); ok {
		return reader.(*proto.Reader)
	}
	reader := proto.NewReader(conn)
	actual, _ := serverTestReaders.LoadOrStore(conn, reader)
	return actual.(*proto.Reader)
}

func serverTestWriter(conn net.Conn) *proto.Writer {
	if writer, ok := serverTestWriters.Load(conn); ok {
		return writer.(*proto.Writer)
	}
	writer := proto.NewWriter(conn)
	actual, _ := serverTestWriters.LoadOrStore(conn, writer)
	return actual.(*proto.Writer)
}

func readMsgOnConn(conn net.Conn) (*proto.Message, error) {
	msg, err := serverTestReader(conn).ReadMsg()
	if err != nil {
		serverTestReaders.Delete(conn)
		serverTestWriters.Delete(conn)
	}
	return msg, err
}

func writeMsgOnConn(conn net.Conn, msg *proto.Message) error {
	err := serverTestWriter(conn).WriteMsg(msg)
	if err != nil {
		serverTestReaders.Delete(conn)
		serverTestWriters.Delete(conn)
	}
	return err
}
