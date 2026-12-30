package controllers

import (
	"encoding/base64"
	"encoding/json"
	"net/http"

	"github.com/Yassinproweb/denric-pos/auth"
	"github.com/Yassinproweb/denric-pos/models"
	"github.com/labstack/echo/v5"
)

// orders controllers
func RenderOrders(c *echo.Context) error {
	isAdmin := auth.IsAdminSession(c)
	business, _ := models.GetBusiness()

	orders := models.FetchOrders()
	for i := range orders {
		orders[i].CalculateOrderTotal()
		// Lets the template show a "Delete" action on canceled orders, but
		// only for the admin — cashiers can view canceled orders, never
		// remove them.
		orders[i].IsAdmin = isAdmin
	}

	data := map[string]any{
		"Business":  business,
		"orders":    orders,
		"IsAdmin":   isAdmin,
		"ActorName": auth.ActorName(c),
	}

	return c.Render(http.StatusOK, "orders.html", data)
}

// RenderEditOrder shows the item-swap page for one order (only usable
// while the order is Confirmed or Packing).
func RenderEditOrder(c *echo.Context) error {
	orderID := c.Param("id")

	orders := models.FetchOrders()
	var order *models.Order
	for i := range orders {
		if orders[i].Name == orderID {
			order = &orders[i]
			break
		}
	}
	if order == nil {
		return c.String(http.StatusNotFound, "Order Not Found")
	}
	order.CalculateOrderTotal()

	quantities := make(map[string]int)
	for _, it := range order.OrderCart {
		quantities[it.PdtName] = it.Quantity
	}

	itemsJSON, _ := json.Marshal(order.OrderCart)

	products := models.FetchProducts()

	data := map[string]any{
		"Order":           order,
		"products":        products,
		"quantities":      quantities,
		"InitialItemsB64": base64.StdEncoding.EncodeToString(itemsJSON),
		"IsAdmin":         auth.IsAdminSession(c),
		"ActorName":       auth.ActorName(c),
	}

	return c.Render(http.StatusOK, "edit_order.html", data)
}

// products controllers
func RenderProducts(c *echo.Context) error {
	products := models.FetchProducts()
	business, _ := models.GetBusiness()

	data := map[string]any{
		"Business":  business,
		"products":  products,
		"IsAdmin":   auth.IsAdminSession(c),
		"ActorName": auth.ActorName(c),
	}

	return c.Render(http.StatusOK, "products.html", data)
}

// RenderNewProduct shows the "add product" form.
func RenderNewProduct(c *echo.Context) error {
	return c.Render(http.StatusOK, "product_new.html", map[string]any{
		"Error":     "",
		"IsAdmin":   auth.IsAdminSession(c),
		"ActorName": auth.ActorName(c),
	})
}
