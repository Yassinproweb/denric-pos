package db

import (
	"context"
	"database/sql"
	"log"
	"strings"

	_ "modernc.org/sqlite"
)

var DB *sql.DB

func ConnectDB() {
	var err error

	DB, err = sql.Open("sqlite", "./pos.db")
	if err != nil {
		log.Fatal(err)
	}

	_, err = DB.Exec(`
		PRAGMA foreign_keys = ON;
		PRAGMA journal_mode = WAL;
	`)

	if err != nil {
		log.Fatal(err)
	}

	createTables()
	migrateSchema()
	SeedDB()

	log.Println("SQLite Connected")
}

// =========================
// MIGRATIONS (for databases created before this feature set existed)
// =========================
//
// createTables() only uses `CREATE TABLE IF NOT EXISTS`, so it will never
// upgrade a table that already exists. migrateSchema() runs on every boot
// and brings older pos.db files up to date without touching fresh ones.
func columnExists(table, column string) bool {
	rows, err := DB.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return false
	}
	defer rows.Close()

	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull int
		var dflt sql.NullString
		var pk int

		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			continue
		}

		if name == column {
			return true
		}
	}

	return false
}

func migrateSchema() {
	// orders.cashier_name — records which cashier (or admin) created the order
	if !columnExists("orders", "cashier_name") {
		if _, err := DB.Exec(`ALTER TABLE orders ADD COLUMN cashier_name TEXT`); err != nil {
			log.Println("migration error (orders.cashier_name):", err)
		}
	}

	// orders.payment_method / orders.amount_tendered — how the order was
	// paid (cash/card/mm) and how much the customer handed over.
	if !columnExists("orders", "payment_method") {
		if _, err := DB.Exec(`ALTER TABLE orders ADD COLUMN payment_method TEXT`); err != nil {
			log.Println("migration error (orders.payment_method):", err)
		}
	}
	if !columnExists("orders", "amount_tendered") {
		if _, err := DB.Exec(`ALTER TABLE orders ADD COLUMN amount_tendered REAL DEFAULT 0`); err != nil {
			log.Println("migration error (orders.amount_tendered):", err)
		}
	}

	// business.logo — the business's uploaded logo, shown in the header in
	// place of the storefront icon (falls back to a one-letter initial).
	if !columnExists("business", "logo") {
		if _, err := DB.Exec(`ALTER TABLE business ADD COLUMN logo TEXT NOT NULL DEFAULT ''`); err != nil {
			log.Println("migration error (business.logo):", err)
		}
	}

	migrateOrdersToDeliveryFlow()
}

// migrateOrdersToDeliveryFlow converts a database created by the old
// restaurant version (DineIn/Takeaway/Delivery, Placed -> Preparing -> ...)
// to the product-delivery flow (Delivery/Pickup, Confirmed -> Packing ->
// Ready -> Transit/Taken). SQLite can't ALTER a CHECK constraint, so the
// orders table is rebuilt, mapping every existing row:
//
//	types:    DineIn, Takeaway -> Pickup          Delivery -> Delivery
//	statuses: Placed -> Confirmed   Preparing -> Packing   Ready -> Ready
//	          Waiting, PickUp -> Ready   Served -> Taken
//	          Delivered -> Transit   Transit/Taken/Canceled unchanged
//
// The old tables/reservations tables are left in place, unused, so no data
// is ever deleted by this migration.
func migrateOrdersToDeliveryFlow() {
	var ordersSQL string
	err := DB.QueryRow(`
		SELECT sql FROM sqlite_master WHERE type = 'table' AND name = 'orders'
	`).Scan(&ordersSQL)
	if err != nil || !strings.Contains(ordersSQL, "'Preparing'") {
		return // fresh database, or already migrated
	}

	ctx := context.Background()
	conn, err := DB.Conn(ctx)
	if err != nil {
		log.Println("migration error (orders rebuild, conn):", err)
		return
	}
	defer conn.Close()

	// Foreign keys must be off while the parent table is swapped, or
	// dropping orders would cascade-delete every order_items row. This
	// pragma is per-connection and a no-op inside a transaction, hence the
	// dedicated connection and the order of operations below.
	if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys = OFF`); err != nil {
		log.Println("migration error (orders rebuild, pragma):", err)
		return
	}
	defer conn.ExecContext(ctx, `PRAGMA foreign_keys = ON`)

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		log.Println("migration error (orders rebuild, begin):", err)
		return
	}

	rollback := func(step string, err error) {
		log.Println("migration error (orders rebuild,", step+"):", err)
		_ = tx.Rollback()
	}

	// Triggers reference orders/order_items; drop them all so the rename
	// below can't trip over them. createTables() recreates every one.
	rows, err := tx.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'trigger'`)
	if err != nil {
		rollback("list triggers", err)
		return
	}
	var triggers []string
	for rows.Next() {
		var n string
		if rows.Scan(&n) == nil {
			triggers = append(triggers, n)
		}
	}
	rows.Close()
	for _, n := range triggers {
		if _, err := tx.ExecContext(ctx, `DROP TRIGGER IF EXISTS "`+n+`"`); err != nil {
			rollback("drop trigger "+n, err)
			return
		}
	}

	steps := []string{
		`CREATE TABLE orders_new (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name TEXT UNIQUE,
			type TEXT NOT NULL CHECK(type IN ('Delivery','Pickup')),
			status TEXT NOT NULL CHECK(
				status IN ('Confirmed','Packing','Ready','Canceled','Transit','Taken')
			) DEFAULT 'Confirmed',
			items INTEGER DEFAULT 0,
			cost REAL DEFAULT 0,
			cust_name TEXT NOT NULL,
			cust_number TEXT NOT NULL,
			destination TEXT,
			cashier_name TEXT,
			payment_method TEXT,
			amount_tendered REAL DEFAULT 0,
			date_time DATETIME DEFAULT CURRENT_TIMESTAMP
		)`,
		`INSERT INTO orders_new (
			id, name, type, status, items, cost, cust_name, cust_number,
			destination, cashier_name, payment_method, amount_tendered, date_time
		)
		SELECT
			id, name,
			CASE type WHEN 'Delivery' THEN 'Delivery' ELSE 'Pickup' END,
			CASE status
				WHEN 'Placed'    THEN 'Confirmed'
				WHEN 'Preparing' THEN 'Packing'
				WHEN 'Waiting'   THEN 'Ready'
				WHEN 'PickUp'    THEN 'Ready'
				WHEN 'Served'    THEN 'Taken'
				WHEN 'Delivered' THEN 'Transit'
				ELSE status
			END,
			items, cost, cust_name, cust_number,
			CASE type WHEN 'Delivery' THEN destination ELSE '' END,
			cashier_name, payment_method, amount_tendered, date_time
		FROM orders`,
		`DROP TABLE orders`,
		`ALTER TABLE orders_new RENAME TO orders`,
	}
	for _, q := range steps {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			rollback("rebuild", err)
			return
		}
	}

	if err := tx.Commit(); err != nil {
		log.Println("migration error (orders rebuild, commit):", err)
		return
	}

	// Recreate the triggers that were dropped above.
	createTables()
	log.Println("migrated orders to the delivery flow (Confirmed/Packing/Ready/Transit/Taken)")
}

func createTables() {

	query := `

	-- =========================
	-- PRODUCTS
	-- =========================

	CREATE TABLE IF NOT EXISTS products (
		id INTEGER PRIMARY KEY AUTOINCREMENT,

		name TEXT UNIQUE NOT NULL,
		description TEXT NOT NULL,

		price REAL NOT NULL CHECK(price >= 0),

		image TEXT NOT NULL
	);

	-- =========================
	-- ORDERS
	-- =========================

	CREATE TABLE IF NOT EXISTS orders (
		id INTEGER PRIMARY KEY AUTOINCREMENT,

		name TEXT UNIQUE,

		type TEXT NOT NULL CHECK(
			type IN (
				'Delivery',
				'Pickup'
			)
		),

		-- Confirmed -> Packing -> Ready, then Transit (Delivery) or Taken (Pickup)
		status TEXT NOT NULL CHECK(
			status IN (
				'Confirmed',
				'Packing',
				'Ready',
				'Canceled',
				'Transit',
				'Taken'
			)
		) DEFAULT 'Confirmed',

		items INTEGER DEFAULT 0,
		cost REAL DEFAULT 0,

		cust_name TEXT NOT NULL,
		cust_number TEXT NOT NULL,

		-- delivery address (empty for Pickup orders)
		destination TEXT,

		cashier_name TEXT,

		-- payment_method: one of 'cash' | 'card' | 'mm' (Airtel/MTN mobile
		-- money), set by the checkout payment popup.
		payment_method TEXT,
		amount_tendered REAL DEFAULT 0,

		date_time DATETIME DEFAULT CURRENT_TIMESTAMP
	);

	-- =========================
	-- BUSINESS (single-tenant: exactly one row, id is always 1)
	-- =========================

	CREATE TABLE IF NOT EXISTS business (
		id INTEGER PRIMARY KEY CHECK(id = 1),

		business_name TEXT NOT NULL,
		restaurant_name TEXT NOT NULL,
		location TEXT NOT NULL,
		logo TEXT NOT NULL DEFAULT '', -- public path under /assets/uploads, '' = none (show initial)

		admin_password_hash TEXT NOT NULL,
		admin_password_salt TEXT NOT NULL,

		cashier_password_hash TEXT NOT NULL,
		cashier_password_salt TEXT NOT NULL,

		created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
		updated_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);

	-- =========================
	-- CASHIERS
	-- =========================
	-- Cashiers don't have their own individual password: they all sign in
	-- with the single shared cashier password that only the admin can set
	-- (business.cashier_password_hash). This table just remembers which
	-- names have already "signed up" vs need to sign up on first use, and
	-- lets us stamp a cashier's name onto orders/receipts.

	CREATE TABLE IF NOT EXISTS cashiers (
		id INTEGER PRIMARY KEY AUTOINCREMENT,

		name TEXT NOT NULL,
		contact TEXT UNIQUE NOT NULL,

		created_at DATETIME DEFAULT CURRENT_TIMESTAMP
	);

	-- =========================
	-- ORDER ITEMS
	-- =========================

	CREATE TABLE IF NOT EXISTS order_items (
	 id INTEGER PRIMARY KEY AUTOINCREMENT,

	 order_name TEXT NOT NULL,
	 pdt_name TEXT NOT NULL,

	 quantity INTEGER NOT NULL,
	 unit_price REAL NOT NULL DEFAULT 0,

	 UNIQUE(order_name, pdt_name),

	 FOREIGN KEY(order_name)
	 REFERENCES orders(name)
	 ON DELETE CASCADE,

	 FOREIGN KEY(pdt_name)
	 REFERENCES products(name)
	);

	CREATE TRIGGER IF NOT EXISTS generate_order_name
	AFTER INSERT ON orders
	FOR EACH ROW
	WHEN NEW.name IS NULL
	BEGIN
    UPDATE orders
    SET name = '#ORD' || printf('%04d', (
        SELECT COALESCE(MAX(CAST(SUBSTR(name, 5) AS INTEGER)), 0) + 1
        FROM orders 
        WHERE name LIKE '#ORD____'
    ))
    WHERE id = NEW.id;
	END;

	-- =========================
	-- AUTO UNIT PRICE
	-- =========================

	CREATE TRIGGER IF NOT EXISTS set_unit_price
	AFTER INSERT ON order_items
	FOR EACH ROW
	WHEN NEW.unit_price = 0
	BEGIN
		UPDATE order_items
		SET unit_price = (
			SELECT price
			FROM products
			WHERE name = NEW.pdt_name
		)
		WHERE id = NEW.id;
	END;

	-- =========================
	-- UPDATE ITEMS COUNT
	-- =========================

	CREATE TRIGGER IF NOT EXISTS update_order_items_count
	AFTER INSERT ON order_items
	FOR EACH ROW
	BEGIN
		UPDATE orders
		SET items = (
			SELECT COALESCE(
				SUM(quantity),
				0
			)
			FROM order_items
			WHERE order_name = NEW.order_name
		)
		WHERE name = NEW.order_name;
	END;

	-- =========================
	-- UPDATE ORDER COST
	-- =========================

	CREATE TRIGGER IF NOT EXISTS update_order_cost
	AFTER INSERT ON order_items
	FOR EACH ROW
	BEGIN

	 UPDATE orders
	 SET cost = (
	  SELECT COALESCE(
	   SUM(quantity * unit_price),
	   0
	  )
	  FROM order_items
	  WHERE order_name = NEW.order_name
	 )
	 WHERE name = NEW.order_name;

	END;

	CREATE TRIGGER IF NOT EXISTS update_order_cost_on_update
	AFTER UPDATE ON order_items
	FOR EACH ROW
	BEGIN

	 UPDATE orders
	 SET cost = (
	  SELECT COALESCE(
	   SUM(quantity * unit_price),
	   0
	  )
	  FROM order_items
	  WHERE order_name = NEW.order_name
	 )
	 WHERE name = NEW.order_name;

	END;

	CREATE TRIGGER IF NOT EXISTS update_order_cost_on_delete
	AFTER DELETE ON order_items
	FOR EACH ROW
	BEGIN

	 UPDATE orders
	 SET cost = (
	  SELECT COALESCE(
	   SUM(quantity * unit_price),
	   0
	  )
	  FROM order_items
	  WHERE order_name = OLD.order_name
	 )
	 WHERE name = OLD.order_name;

	END;

	`

	_, err := DB.Exec(query)

	if err != nil {
		log.Fatal(err)
	}
}

// SeedDB intentionally seeds nothing: a new company adds its own products
// (Products -> Add) and orders come from real sales.
func SeedDB() {}
