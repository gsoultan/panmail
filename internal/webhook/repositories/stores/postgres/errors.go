package postgres

import "errors"

// errDeliveryNotConnected is the delivery store's answer before first-run
// setup has installed a database.
var errDeliveryNotConnected = errors.New("database is not connected")
