package stock

import "encoding/json"

type request struct {
	SKU string
	Qty int
}

func Handle(s Service, body []byte) int {
	var r request
	if json.Unmarshal(body, &r) != nil {
		return 400
	}
	return s.Sell(r.SKU, r.Qty)
}
