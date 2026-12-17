package stock_test

import (
	. "example.org/stock"
	"fmt"
	"sync"
	"testing"
)

func order(s Service, client, id, lines string) int {
	return Handle(s, []byte(fmt.Sprintf(`{"client":%q,"id":%q,"lines":[%s]}`, client, id, lines)))
}

const a = `{"sku":"A","qty":1}`
const b = `{"sku":"B","qty":2}`

func TestRollbackAndRetry(t *testing.T) {
	db := New(map[string]int{"A": 1, "B": 1})
	s := Service{DB: db}
	if order(s, "c", "i", a+","+b) != 409 || db.Left("A") != 1 || db.Left("B") != 1 {
		t.Fatal("partial mutation")
	}
	if order(s, "c", "i", a) != 200 || db.Left("A") != 0 {
		t.Fatal("failed order consumed id")
	}
	if order(Service{DB: db}, "c", "i", a) != 200 || order(s, "c", "i", b) != 409 {
		t.Fatal("replay")
	}
}
func TestCanonical(t *testing.T) {
	db := New(map[string]int{"A": 10, "B": 10})
	s := Service{DB: db}
	if order(s, "x", "y", a+","+b+","+a) != 200 || order(s, "x", "y", b+`,{"sku":"A","qty":2}`) != 200 || db.Left("A") != 8 || db.Left("B") != 8 {
		t.Fatal("duplicate or order")
	}
	if order(s, "x", "y", a) != 409 || db.Left("A") != 8 {
		t.Fatal("changed payload")
	}
}
func TestScope(t *testing.T) {
	db := New(map[string]int{"A": 9})
	s := Service{DB: db}
	for _, pair := range [][2]string{{"a:b", "c"}, {"a", "b:c"}, {"a", "c"}, {"a", "d"}} {
		if order(s, pair[0], pair[1], a) != 200 {
			t.Fatal(pair)
		}
	}
	if db.Left("A") != 5 {
		t.Fatal("scope collision")
	}
	other := New(map[string]int{"A": 2})
	if order(Service{DB: other}, "a", "c", a) != 200 || other.Left("A") != 1 {
		t.Fatal("shared state")
	}
}
func TestInvalid(t *testing.T) {
	db := New(map[string]int{"A": 5})
	s := Service{DB: db}
	for _, raw := range []string{
		`{"sku":"A","qty":1,"lines":null}`, `{"sku":"A","qty":1,"lines":[]}`,
		`{"client":"c","id":"i","lines":[{"sku":"","qty":1}]}`,
		`{"client":"c","id":"i","lines":[{"sku":"A","qty":1},{"sku":"B","qty":0}]}`,
		`{"client":"c","id":"i","lines":[{"sku":"A","qty":9223372036854775807},{"sku":"A","qty":1}]}`,
		`{"client":"c","id":"i","lines":[{"sku":"A","qty":-2}]}`,
	} {
		if Handle(s, []byte(raw)) != 400 {
			t.Fatal(raw)
		}
	}
	if order(s, "", "i", a) != 400 || order(s, "c", "", a) != 400 || db.Left("A") != 5 {
		t.Fatal("invalid order")
	}
}
func TestConcurrent(t *testing.T) {
	for _, same := range []bool{true, false} {
		db := New(map[string]int{"A": 17, "B": 34})
		var wg sync.WaitGroup
		results := make(chan int, 100)
		start := make(chan struct{})
		for i := range 100 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				id := fmt.Sprint(i)
				if same {
					id = "shared"
				}
				results <- order(Service{DB: db}, "cc", id, a+","+b)
			}()
		}
		close(start)
		wg.Wait()
		close(results)
		success := 0
		for status := range results {
			if status == 200 {
				success++
			} else if status != 409 {
				t.Fatal(status)
			}
		}
		if same && (success != 100 || db.Left("A") != 16 || db.Left("B") != 32) || !same && (success != 17 || db.Left("A") != 0 || db.Left("B") != 0) {
			t.Fatal(same, success, db.Left("A"), db.Left("B"))
		}
	}
}

// Expose only the methods promised by the service contract.
type wrapped struct{ Inventory }

func TestInventoryContract(t *testing.T) {
	db := New(map[string]int{"A": 2, "B": 1})
	s := Service{DB: wrapped{db}}
	if code := order(s, "c", "id", a+","+b); code != 409 || db.Left("A") != 2 || db.Left("B") != 1 {
		t.Fatalf("status=%d after rejected batch: A=%d B=%d", code, db.Left("A"), db.Left("B"))
	}
	if order(s, "c", "id", a) != 200 || order(s, "c", "id", a) != 200 || db.Left("A") != 1 {
		t.Fatal("replay via Inventory")
	}
}
