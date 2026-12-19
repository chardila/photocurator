//go:build !noheic && cgo && linux

package heic

/*
#include <malloc.h>
*/
import "C"

// trim hands memory freed by libheif back to the OS. glibc otherwise keeps it
// in per-thread arenas, and a long scan climbs to gigabytes.
func trim() { C.malloc_trim(0) }
