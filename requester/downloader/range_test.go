package downloader_test

import (
	"fmt"
	"testing"

	"github.com/qjfoidnh/BaiduPCS-Go/requester/transfer"
)

func TestRangeListGen(t *testing.T) {
	gen1 := transfer.NewRangeListGenDefault(1024, 0, 0, 10)
	gen2 := transfer.NewRangeListGenBlockSize(1024, 0, 53)

	for mode, gen := range []*transfer.RangeListGen{gen1, gen2} {
		fmt.Printf("[%d] ----\n", mode+1)
		for {
			_, r := gen.GenRange()
			if r == nil {
				break
			}
			fmt.Println(r.ShowDetails())
		}
		fmt.Println()
	}
}
