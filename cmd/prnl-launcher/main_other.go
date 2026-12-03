//go:build !windows

package main

import "fmt"

func main() {
	fmt.Println("The PRNL portable terminal launcher is available on Windows only. Run pornaul directly on this platform.")
}
