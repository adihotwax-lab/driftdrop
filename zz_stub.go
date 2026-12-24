package main

import "syscall"

var socketControl func(network, address string, c syscall.RawConn) error
