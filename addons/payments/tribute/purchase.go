package main

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/getmikan/marketplace/addons/internal/provider"
)

// purchase is a digital product bought, as Tribute's notification has it.
type purchase struct {
	id, product int64
	buyer       int64 // the Telegram id, 0 for a buyer without one
}

// purchaseOf reads a notification of Tribute. false: it is of another event (a subscription, a donation,
// a physical order, a refund).
func purchaseOf(body []byte) (purchase, bool, error) {
	var event struct {
		Name    string          `json:"name"`
		Payload json.RawMessage `json:"payload"`
	}
	if json.Unmarshal(body, &event) != nil || event.Name == "" {
		return purchase{}, false, provider.BadRequest("not a Tribute webhook")
	}
	// Tribute's documents write both new_digital_product and newDigitalProduct.
	if strings.ToLower(strings.ReplaceAll(event.Name, "_", "")) != "newdigitalproduct" {
		return purchase{}, false, nil
	}
	var sold struct {
		Product  flexID `json:"product_id"`
		Purchase flexID `json:"purchase_id"`
		Buyer    flexID `json:"telegram_user_id"`
	}
	if json.Unmarshal(event.Payload, &sold) != nil || sold.Product <= 0 || sold.Purchase <= 0 {
		return purchase{}, false, provider.BadRequest("a purchase without a product or a purchase id")
	}
	return purchase{id: int64(sold.Purchase), product: int64(sold.Product), buyer: int64(sold.Buyer)}, true, nil
}

// flexID takes an id as a JSON number or a string of digits; null leaves it 0.
type flexID int64

func (f *flexID) UnmarshalJSON(raw []byte) error {
	if string(raw) == "null" {
		return nil
	}
	digits := string(raw)
	if raw[0] == '"' {
		if err := json.Unmarshal(raw, &digits); err != nil {
			return err
		}
	}
	n, err := strconv.ParseInt(digits, 10, 64)
	*f = flexID(n)
	return err
}
