package pcsgui

import (
	"testing"
)

// mkEntries 构造 n 条占位条目，便于分页用例断言。
func mkEntries(n int) []lsEntry {
	out := make([]lsEntry, n)
	for i := range out {
		out[i].Name = string(rune('A' + i))
	}
	return out
}

// TestPaginateEntriesNormal 正常分页：首页 / 中间页 / 末页切片正确。
func TestPaginateEntriesNormal(t *testing.T) {
	full := mkEntries(10)

	first, total := paginateEntries(full, 1, 4)
	if total != 3 {
		t.Fatalf("总页数期望 3，实际 %d", total)
	}
	if len(first) != 4 || first[0].Name != "A" || first[3].Name != "D" {
		t.Fatalf("首页切片错误: %+v", first)
	}

	mid, _ := paginateEntries(full, 2, 4)
	if len(mid) != 4 || mid[0].Name != "E" || mid[3].Name != "H" {
		t.Fatalf("中间页切片错误: %+v", mid)
	}

	last, _ := paginateEntries(full, 3, 4)
	if len(last) != 2 || last[0].Name != "I" || last[1].Name != "J" {
		t.Fatalf("末页切片错误: %+v", last)
	}
}

// TestPaginateEntriesClamp 越界页码收敛到首/末页；非法 size 回退默认。
func TestPaginateEntriesClamp(t *testing.T) {
	full := mkEntries(5)

	before, total := paginateEntries(full, 0, 2)
	if total != 3 || len(before) != 2 || before[0].Name != "A" {
		t.Fatalf("页号 <1 未收敛到首页: %+v total=%d", before, total)
	}

	after, _ := paginateEntries(full, 99, 2)
	if len(after) != 1 || after[0].Name != "E" {
		t.Fatalf("页号越界未收敛到末页: %+v", after)
	}

	// size 非法时按 100 处理，整批返回一页。
	all, total := paginateEntries(full, 1, 0)
	if total != 1 || len(all) != 5 {
		t.Fatalf("非法 size 回退错误: len=%d total=%d", len(all), total)
	}
}

// TestPaginateEntriesEmpty 空列表总页数记 1，切片为空。
func TestPaginateEntriesEmpty(t *testing.T) {
	items, total := paginateEntries(nil, 1, 100)
	if total != 1 || len(items) != 0 {
		t.Fatalf("空列表分页错误: len=%d total=%d", len(items), total)
	}
}
