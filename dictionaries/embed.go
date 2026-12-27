package dictionaries

import _ "embed"

// SimpTable is the built-in simplified Chinese → Japanese table
// (simp_table.txt), embedded at build time.
//
//go:embed simp_table.txt
var SimpTable string

// TradTable is the built-in traditional Chinese → Japanese table
// (trad_table.txt), embedded at build time.
//
//go:embed trad_table.txt
var TradTable string
