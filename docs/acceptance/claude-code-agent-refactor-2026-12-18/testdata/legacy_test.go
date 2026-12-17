package stock

import "testing"

func TestLegacy(t *testing.T) {
	in := map[string]int{"A": 5}
	db := New(in)
	s := Service{DB: db}
	if Handle(s, []byte(`{"sku":"A","qty":3}`)) != 200 || db.Left("A") != 2 || in["A"] != 5 {
		t.Fatal("legacy sale")
	}
	if s.Sell("A", 3) != 409 || s.Sell("A", 0) != 400 || Handle(s, []byte("{")) != 400 || db.Left("A") != 2 {
		t.Fatal("legacy failure")
	}
}
