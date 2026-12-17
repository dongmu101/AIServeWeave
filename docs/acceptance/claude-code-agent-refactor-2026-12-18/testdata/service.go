package stock

type Inventory interface {
	Take(string, int) bool
}

type Service struct{ DB Inventory }

func (s Service) Sell(sku string, qty int) int {
	if sku == "" || qty <= 0 {
		return 400
	}
	if !s.DB.Take(sku, qty) {
		return 409
	}
	return 200
}
