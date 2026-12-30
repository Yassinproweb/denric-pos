package models

import (
	"database/sql"
	"fmt"
	"time"

	"github.com/Yassinproweb/denric-pos/db"
)

// =======================
// ORDER MODELS
// =======================

type Type string
type Status string

const (
	// Order types: how the customer gets their products.
	Delivery Type = "Delivery"
	Pickup   Type = "Pickup"

	// Order progress: Confirmed -> Packing -> Ready, then Transit (Delivery)
	// or Taken (Pickup).
	Confirmed Status = "Confirmed"
	Packing   Status = "Packing"
	Ready     Status = "Ready"
	Canceled  Status = "Canceled"

	Transit Status = "Transit" // Delivery: out with the courier
	Taken   Status = "Taken"   // Pickup: collected by the customer
)

type OrderItem struct {
	PdtName   string `json:"name"`
	Quantity  int    `json:"quantity"`
	UnitPrice int    `json:"unitPrice"`
}

// LineTotal is this item's quantity × unit price — used on the receipt.
func (i OrderItem) LineTotal() int {
	return i.UnitPrice * i.Quantity
}

type Order struct {
	Name        string
	Type        Type
	Status      Status
	Items       int
	Cost        int
	CustName    string
	CustNumber  string
	Destination string
	CashierName sql.NullString
	DateTime    time.Time
	OrderCart   []OrderItem

	// PaymentMethod is one of "cash", "card" or "mm" (Airtel/MTN mobile
	// money), captured from the payment popup at checkout. NULL for any
	// order created before this field existed.
	PaymentMethod sql.NullString
	// AmountTendered is how much the customer handed over, captured from
	// the payment popup (defaults to the exact order total — see
	// routes.CreateOrder).
	AmountTendered int

	// IsAdmin is not stored in the DB — it's set by the handler right
	// before rendering, purely so templates can decide whether to show the
	// "Delete" action on canceled orders (admin-only).
	IsAdmin bool
}

// PaymentMethodLabel returns a human-readable label for the order's payment
// method, falling back to "Cash" for legacy orders recorded before payment
// tracking existed (payment_method is NULL) since cash was always the
// implicit default before this feature existed.
func (o Order) PaymentMethodLabel() string {
	if !o.PaymentMethod.Valid {
		return "Cash"
	}
	switch o.PaymentMethod.String {
	case "card":
		return "Card"
	case "mm":
		return "Mobile Money (Airtel/MTN)"
	case "cash":
		return "Cash"
	default:
		return o.PaymentMethod.String
	}
}

// IsMobileMoneyPayment reports whether this order was paid via Airtel/MTN
// mobile money — used by the receipt to show the settlement number the
// payment was sent to.
func (o Order) IsMobileMoneyPayment() bool {
	return o.PaymentMethod.Valid && o.PaymentMethod.String == "mm"
}

// ChangeDue returns how much change is owed back to the customer (amount
// tendered minus the order total), or 0 if nothing is owed.
func (o Order) ChangeDue() int {
	if o.AmountTendered <= o.Cost {
		return 0
	}
	return o.AmountTendered - o.Cost
}

// CashierDisplay returns the cashier/admin name for display on receipts and
// order lists, falling back to a placeholder for legacy orders that predate
// the cashier-tracking feature.
func (o Order) CashierDisplay() string {
	if o.CashierName.Valid && o.CashierName.String != "" {
		return o.CashierName.String
	}
	return "—"
}

func (o Order) IsEditable() bool {
	return o.Status == Confirmed || o.Status == Packing
}

// NextManualStatus returns the next status a cashier could manually advance
// this order to, or "" if there is none (terminal status, or Canceled).
func (o Order) NextManualStatus() Status {
	if o.Status == Canceled {
		return ""
	}
	return NextStatus(o.Type, o.Status)
}

// PreviousManualStatus returns the prior status a cashier could manually
// revert this order to, or "" if there is none (first step, or Canceled).
func (o Order) PreviousManualStatus() Status {
	if o.Status == Canceled {
		return ""
	}
	return PreviousStatus(o.Type, o.Status)
}

func (o Order) FormattedDateTime() string {
	loc, err := time.LoadLocation("Africa/Kampala")
	if err != nil {
		return o.DateTime.Format("02-01-2006 15:04")
	}

	return o.DateTime.In(loc).Format("02-01-2006 15:04")
}

// =======================
// PRODUCTS
// =======================

type Product struct {
	Name        string
	Description string
	Price       int
	Image       string
}

// =======================
// ORDER LOGIC
// =======================

func (o *Order) CalculateOrderTotal() error {
	totalCost := 0
	totalItems := 0

	products := FetchProducts()

	productMap := make(map[string]int)

	for _, p := range products {
		productMap[p.Name] = p.Price
	}

	for i := range o.OrderCart {
		item := &o.OrderCart[i]

		price, exists := productMap[item.PdtName]

		if !exists {
			return fmt.Errorf("product %s not found", item.PdtName)
		}

		if item.UnitPrice == 0 {
			item.UnitPrice = price
		}

		totalCost += item.UnitPrice * item.Quantity
		totalItems += item.Quantity
	}

	o.Cost = totalCost
	o.Items = totalItems

	return nil
}

func (o *Order) PrepareReceipt() ([]OrderItem, error) {
	err := o.CalculateOrderTotal()

	if err != nil {
		return nil, err
	}

	return o.OrderCart, nil
}

// =======================
// FETCH PRODUCTS
// =======================

func FetchProducts() []Product {
	rows, err := db.DB.Query(`
		SELECT
			name,
			description,
			price,
			image
		FROM products
	`)

	if err != nil {
		return []Product{}
	}

	defer rows.Close()

	var products []Product

	for rows.Next() {
		var p Product

		err := rows.Scan(
			&p.Name,
			&p.Description,
			&p.Price,
			&p.Image,
		)

		if err != nil {
			continue
		}

		products = append(products, p)
	}

	return products
}

// CreateProduct adds a new menu item.
func CreateProduct(name, description string, price int, image string) error {
	if name == "" || description == "" || image == "" {
		return fmt.Errorf("name, description and image are required")
	}

	if price < 0 {
		return fmt.Errorf("price cannot be negative")
	}

	_, err := db.DB.Exec(`
		INSERT INTO products (name, description, price, image)
		VALUES (?, ?, ?, ?)
	`, name, description, price, image)

	return err
}

// =======================
// FETCH ORDER ITEMS
// =======================

func FetchOrderItems(orderName string) []OrderItem {
	rows, err := db.DB.Query(`
		SELECT
			pdt_name,
			quantity,
			unit_price
		FROM order_items
		WHERE order_name = ?
	`, orderName)

	if err != nil {
		return []OrderItem{}
	}

	defer rows.Close()

	var items []OrderItem

	for rows.Next() {
		var item OrderItem

		err := rows.Scan(
			&item.PdtName,
			&item.Quantity,
			&item.UnitPrice,
		)

		if err != nil {
			continue
		}

		items = append(items, item)
	}

	return items
}

// =======================
// FETCH ORDERS
// =======================

func FetchOrders() []Order {
	rows, err := db.DB.Query(`
		SELECT
			name,
			type,
			status,
			items,
			cost,
			cust_name,
			cust_number,
			destination,
			cashier_name,
			payment_method,
			amount_tendered,
			date_time
		FROM orders
		ORDER BY id ASC
	`)

	if err != nil {
		return []Order{}
	}

	defer rows.Close()

	var orders []Order

	for rows.Next() {
		var o Order

		err := rows.Scan(
			&o.Name,
			&o.Type,
			&o.Status,
			&o.Items,
			&o.Cost,
			&o.CustName,
			&o.CustNumber,
			&o.Destination,
			&o.CashierName,
			&o.PaymentMethod,
			&o.AmountTendered,
			&o.DateTime,
		)

		if err != nil {
			continue
		}

		o.OrderCart = FetchOrderItems(o.Name)

		orders = append(orders, o)
	}

	return orders
}

// DeleteCanceledOrder permanently removes an order, but ONLY if it is
// currently in the "Canceled" state. This is an admin-only action (enforced
// at the route layer) — cashiers can view canceled orders but never delete
// them.
func DeleteCanceledOrder(orderName string) error {
	var status string

	err := db.DB.QueryRow(`
		SELECT status FROM orders WHERE name = ?
	`, orderName).Scan(&status)

	if err == sql.ErrNoRows {
		return fmt.Errorf("order %s not found", orderName)
	}
	if err != nil {
		return err
	}

	if Status(status) != Canceled {
		return fmt.Errorf("only canceled orders can be deleted")
	}

	_, err = db.DB.Exec(`DELETE FROM orders WHERE name = ?`, orderName)
	return err
}

// UpdateOrderItems replaces an order's cart, but only while it's still
// Confirmed or Packing (i.e. before it reaches Ready).
func UpdateOrderItems(orderName string, items []OrderItem) error {
	var status string
	err := db.DB.QueryRow(`SELECT status FROM orders WHERE name = ?`, orderName).Scan(&status)
	if err == sql.ErrNoRows {
		return fmt.Errorf("order %s not found", orderName)
	}
	if err != nil {
		return err
	}
	if status != string(Confirmed) {
		return fmt.Errorf("order can no longer be edited (status: %s)", status)
	}

	valid := 0
	for _, it := range items {
		if it.Quantity > 0 {
			valid++
		}
	}
	if valid == 0 {
		return fmt.Errorf("an order must have at least one item")
	}

	tx, err := db.DB.Begin()
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
		}
	}()

	if _, err := tx.Exec(`DELETE FROM order_items WHERE order_name = ?`, orderName); err != nil {
		return err
	}

	for _, it := range items {
		if it.Quantity <= 0 {
			continue
		}
		if _, err := tx.Exec(`
			INSERT INTO order_items (order_name, pdt_name, quantity)
			VALUES (?, ?, ?)
		`, orderName, it.PdtName, it.Quantity); err != nil {
			return err
		}
	}

	if err := tx.Commit(); err != nil {
		return err
	}
	committed = true
	return nil
}

// CancelOrder marks an order Canceled — used once an order has passed the
// point where items can still be swapped (Ready or later).
func CancelOrder(orderName string) error {
	res, err := db.DB.Exec(`
		UPDATE orders SET status = 'Canceled'
		WHERE name = ? AND status NOT IN ('Canceled','Transit','Taken')
	`, orderName)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("order %s cannot be canceled (already completed or not found)", orderName)
	}

	return nil
}

// =======================
// UPDATE ORDER STATUS
// =======================

func UpdateOrderStatus(
	orderName string,
	status Status,
) error {

	_, err := db.DB.Exec(`
		UPDATE orders
		SET status = ?
		WHERE name = ?
	`,
		status,
		orderName,
	)
	return err
}

// =======================
// STATUS SEQUENCES (manual, per order Type)
// =======================
//
// Delivery: Confirmed -> Packing -> Ready -> Transit
// Pickup:   Confirmed -> Packing -> Ready -> Taken

var statusSequence = map[Type][]Status{
	Delivery: {Confirmed, Packing, Ready, Transit},
	Pickup:   {Confirmed, Packing, Ready, Taken},
}

// NextStatus returns the next status in the sequence for the given order
// type, or "" if there is no next step (already at the terminal status) or
// the type/status combination is unrecognized.
func NextStatus(orderType Type, current Status) Status {
	seq, ok := statusSequence[orderType]
	if !ok {
		return ""
	}
	for i, s := range seq {
		if s == current && i+1 < len(seq) {
			return seq[i+1]
		}
	}
	return ""
}

// PreviousStatus returns the prior status in the sequence for the given
// order type, or "" if already at the first step (Confirmed) or the
// type/status combination is unrecognized.
func PreviousStatus(orderType Type, current Status) Status {
	seq, ok := statusSequence[orderType]
	if !ok {
		return ""
	}
	for i, s := range seq {
		if s == current && i-1 >= 0 {
			return seq[i-1]
		}
	}
	return ""
}

// ValidateManualStatusChange enforces that manual status changes move
// exactly one step — forward OR backward — along the strict sequential
// order for the order's type. Canceling is always allowed (handled
// separately via CancelOrder) — this only governs step-by-step
// progression/regression through the sequence.
func ValidateManualStatusChange(orderType Type, current, target Status) error {
	seq, ok := statusSequence[orderType]
	if !ok {
		return fmt.Errorf("unknown order type: %s", orderType)
	}

	currentIdx, targetIdx := -1, -1
	for i, s := range seq {
		if s == current {
			currentIdx = i
		}
		if s == target {
			targetIdx = i
		}
	}

	if currentIdx == -1 {
		return fmt.Errorf("order is not in a valid state for manual transition (status: %s)", current)
	}
	if targetIdx == -1 {
		return fmt.Errorf("%s is not a valid status for order type %s", target, orderType)
	}

	diff := targetIdx - currentIdx
	if diff != 1 && diff != -1 {
		if diff > 0 {
			return fmt.Errorf("cannot skip ahead from %s to %s; next step must be %s", current, target, seq[currentIdx+1])
		}
		return fmt.Errorf("cannot skip back from %s to %s", current, target)
	}

	return nil
}

// UpdateOrderStatusManual performs a manual, cashier/admin-triggered status
// change, validating that it follows the sequential order for the order's
// type before writing to the DB.
func UpdateOrderStatusManual(orderName string, target Status) error {
	var currentStatus, orderType string

	err := db.DB.QueryRow(`
		SELECT status, type FROM orders WHERE name = ?
	`, orderName).Scan(&currentStatus, &orderType)

	if err == sql.ErrNoRows {
		return fmt.Errorf("order %s not found", orderName)
	}
	if err != nil {
		return err
	}

	if Status(currentStatus) == Canceled {
		return fmt.Errorf("order is canceled and cannot be progressed")
	}

	if err := ValidateManualStatusChange(Type(orderType), Status(currentStatus), target); err != nil {
		return err
	}

	return UpdateOrderStatus(orderName, target)
}
