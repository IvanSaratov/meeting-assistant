package postgres

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"net"

	"github.com/lib/pq"
	"github.com/lib/pq/pqerror"
)

func databaseUnavailable(err error) bool {
	var serverErr *pq.Error
	if errors.As(err, &serverErr) {
		switch serverErr.Code {
		case pqerror.AdminShutdown, pqerror.CrashShutdown, pqerror.CannotConnectNow, pqerror.TooManyConnections,
			pqerror.ConnectionException, pqerror.ConnectionDoesNotExist, pqerror.ConnectionFailure,
			pqerror.SQLClientUnableToEstablishSQLConnection, pqerror.TransactionResolutionUnknown:
			return true
		}
		return false
	}
	var networkErr *net.OpError
	return errors.As(err, &networkErr) || errors.Is(err, driver.ErrBadConn) || errors.Is(err, sql.ErrConnDone) ||
		errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF)
}
