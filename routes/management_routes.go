package routes

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Yassinproweb/denric-pos/auth"
	"github.com/Yassinproweb/denric-pos/models"
	"github.com/labstack/echo/v5"
)

// =======================
// PRODUCTS
// =======================

const uploadsDir = "static/assets/uploads"

// saveUploadedImage saves an uploaded product image (if any) under
// static/assets/uploads and returns its public URL path (e.g.
// "/assets/uploads/169..._burger.jpg"). Returns ("", nil) if no file was
// uploaded, so the caller can fall back to a manually typed image path.
func saveUploadedImage(c *echo.Context, fieldName string) (string, error) {
	fileHeader, err := c.FormFile(fieldName)
	if err != nil {
		// No file provided is not an error — it's optional.
		return "", nil
	}

	if err := os.MkdirAll(uploadsDir, 0755); err != nil {
		return "", err
	}

	src, err := fileHeader.Open()
	if err != nil {
		return "", err
	}
	defer src.Close()

	ext := filepath.Ext(fileHeader.Filename)
	safeName := fmt.Sprintf("%d%s", time.Now().UnixNano(), strings.ToLower(ext))
	destPath := filepath.Join(uploadsDir, safeName)

	dest, err := os.Create(destPath)
	if err != nil {
		return "", err
	}
	defer dest.Close()

	if _, err := io.Copy(dest, src); err != nil {
		return "", err
	}

	return "/assets/uploads/" + safeName, nil
}

type CreateProductRequest struct {
	Name        string `form:"name"`
	Description string `form:"description"`
	Price       string `form:"price"`
	Image       string `form:"image"` // manually typed path/URL, used if no file is uploaded
}

func renderProductFormError(c *echo.Context, message string) error {
	return c.Render(http.StatusOK, "product_new.html", map[string]any{
		"Error":     message,
		"IsAdmin":   auth.IsAdminSession(c),
		"ActorName": auth.ActorName(c),
	})
}

// CreateProductRoute adds a new menu item. The image can either be uploaded
// as a file (field "image_file") or given as a path/URL (field "image").
func CreateProductRoute(c *echo.Context) error {
	var req CreateProductRequest
	if err := c.Bind(&req); err != nil {
		return renderProductFormError(c, "Invalid form data. Please try again.")
	}

	price, err := strconv.Atoi(strings.TrimSpace(req.Price))
	if err != nil {
		return renderProductFormError(c, "Price must be a whole number.")
	}

	imagePath, err := saveUploadedImage(c, "image_file")
	if err != nil {
		return renderProductFormError(c, "Could not save the uploaded image: "+err.Error())
	}
	if imagePath == "" {
		imagePath = strings.TrimSpace(req.Image)
	}

	if err := models.CreateProduct(req.Name, req.Description, price, imagePath); err != nil {
		return renderProductFormError(c, err.Error())
	}

	return c.Redirect(http.StatusSeeOther, "/pos/products")
}

// DeleteOrderRoute permanently deletes an order. Only reachable by the
// admin (the route is wrapped with auth.RequireAdmin), and only succeeds if
// the order is already Canceled — this is what lets cashiers view canceled
// orders without being able to remove them.
func DeleteOrderRoute(c *echo.Context) error {
	orderID := c.Param("id")

	if err := models.DeleteCanceledOrder(orderID); err != nil {
		return c.String(http.StatusBadRequest, err.Error())
	}

	return c.Redirect(http.StatusSeeOther, "/pos/orders")
}
