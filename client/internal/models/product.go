package models

import (
	"time"
)

// Product represents a Target product with all relevant information
type Product struct {
	SKU         string    `json:"sku" yaml:"sku"`
	TCIN        string    `json:"tcin" yaml:"tcin"`
	Title       string    `json:"title" yaml:"title"`
	Brand       string    `json:"brand" yaml:"brand"`
	Description string    `json:"description" yaml:"description"`
	Price       Price     `json:"price" yaml:"price"`
	Images      []string  `json:"images" yaml:"images"`
	Availability Availability `json:"availability" yaml:"availability"`
	Categories  []string  `json:"categories" yaml:"categories"`
	Specifications map[string]string `json:"specifications" yaml:"specifications"`
	Variants    []ProductVariant `json:"variants,omitempty" yaml:"variants,omitempty"`
	UpdatedAt   time.Time `json:"updated_at" yaml:"updated_at"`
}

// Price contains pricing information
type Price struct {
	Current    float64 `json:"current" yaml:"current"`
	Regular    float64 `json:"regular" yaml:"regular"`
	Sale       float64 `json:"sale,omitempty" yaml:"sale,omitempty"`
	Currency   string  `json:"currency" yaml:"currency"`
	OnSale     bool    `json:"on_sale" yaml:"on_sale"`
	SaleEndDate *time.Time `json:"sale_end_date,omitempty" yaml:"sale_end_date,omitempty"`
}

// Availability contains stock and availability information
type Availability struct {
	InStock      bool      `json:"in_stock" yaml:"in_stock"`
	Quantity     int       `json:"quantity,omitempty" yaml:"quantity,omitempty"`
	StoreStock   []StoreAvailability `json:"store_stock,omitempty" yaml:"store_stock,omitempty"`
	OnlineOnly   bool      `json:"online_only" yaml:"online_only"`
	PreOrder     bool      `json:"pre_order" yaml:"pre_order"`
	BackOrder    bool      `json:"back_order" yaml:"back_order"`
	RestockDate  *time.Time `json:"restock_date,omitempty" yaml:"restock_date,omitempty"`
	LastChecked  time.Time `json:"last_checked" yaml:"last_checked"`
}

// StoreAvailability represents availability at a specific store
type StoreAvailability struct {
	StoreID     string `json:"store_id" yaml:"store_id"`
	StoreName   string `json:"store_name" yaml:"store_name"`
	InStock     bool   `json:"in_stock" yaml:"in_stock"`
	Quantity    int    `json:"quantity,omitempty" yaml:"quantity,omitempty"`
	LastUpdated time.Time `json:"last_updated" yaml:"last_updated"`
}

// ProductVariant represents different variants of a product (sizes, colors, etc.)
type ProductVariant struct {
	SKU           string            `json:"sku" yaml:"sku"`
	TCIN          string            `json:"tcin" yaml:"tcin"`
	Attributes    map[string]string `json:"attributes" yaml:"attributes"` // e.g., "size": "M", "color": "Red"
	Price         Price             `json:"price" yaml:"price"`
	Availability  Availability      `json:"availability" yaml:"availability"`
	Images        []string          `json:"images,omitempty" yaml:"images,omitempty"`
}

// CartItem represents an item in the shopping cart
type CartItem struct {
	Product     Product `json:"product" yaml:"product"`
	Quantity    int     `json:"quantity" yaml:"quantity"`
	VariantSKU  string  `json:"variant_sku,omitempty" yaml:"variant_sku,omitempty"`
	AddedAt     time.Time `json:"added_at" yaml:"added_at"`
	
	// Target-specific cart data
	CartItemID  string  `json:"cart_item_id,omitempty" yaml:"cart_item_id,omitempty"`
	LineItemID  string  `json:"line_item_id,omitempty" yaml:"line_item_id,omitempty"`
}

// Cart represents a shopping cart
type Cart struct {
	ID           string     `json:"id" yaml:"id"`
	AccountID    string     `json:"account_id" yaml:"account_id"`
	Items        []CartItem `json:"items" yaml:"items"`
	Subtotal     float64    `json:"subtotal" yaml:"subtotal"`
	Tax          float64    `json:"tax" yaml:"tax"`
	Shipping     float64    `json:"shipping" yaml:"shipping"`
	Total        float64    `json:"total" yaml:"total"`
	Currency     string     `json:"currency" yaml:"currency"`
	CreatedAt    time.Time  `json:"created_at" yaml:"created_at"`
	UpdatedAt    time.Time  `json:"updated_at" yaml:"updated_at"`
	ExpiresAt    *time.Time `json:"expires_at,omitempty" yaml:"expires_at,omitempty"`
	
	// Target-specific cart data
	GuestID      string     `json:"guest_id,omitempty" yaml:"guest_id,omitempty"`
	LocationID   string     `json:"location_id,omitempty" yaml:"location_id,omitempty"`
}

// TaskRequest represents a bot task request
type TaskRequest struct {
	ID          string    `json:"id" yaml:"id"`
	Type        TaskType  `json:"type" yaml:"type"`
	AccountID   string    `json:"account_id" yaml:"account_id"`
	ProfileID   string    `json:"profile_id" yaml:"profile_id"`
	ProductSKU  string    `json:"product_sku" yaml:"product_sku"`
	Quantity    int       `json:"quantity" yaml:"quantity"`
	MaxPrice    float64   `json:"max_price,omitempty" yaml:"max_price,omitempty"`
	Timeout     int       `json:"timeout" yaml:"timeout"` // seconds
	RetryCount  int       `json:"retry_count" yaml:"retry_count"`
	Priority    int       `json:"priority" yaml:"priority"`
	CreatedAt   time.Time `json:"created_at" yaml:"created_at"`
	ScheduledAt *time.Time `json:"scheduled_at,omitempty" yaml:"scheduled_at,omitempty"`
}

// TaskType represents the type of task to perform
type TaskType string

const (
	TaskTypeMonitor  TaskType = "monitor"
	TaskTypeCheckout TaskType = "checkout"
	TaskTypeRestock  TaskType = "restock"
	TaskTypeCart     TaskType = "cart"
)

// TaskResult represents the result of a bot task
type TaskResult struct {
	TaskID      string        `json:"task_id" yaml:"task_id"`
	Success     bool          `json:"success" yaml:"success"`
	Message     string        `json:"message" yaml:"message"`
	Error       string        `json:"error,omitempty" yaml:"error,omitempty"`
	Data        interface{}   `json:"data,omitempty" yaml:"data,omitempty"`
	Duration    time.Duration `json:"duration" yaml:"duration"`
	CompletedAt time.Time     `json:"completed_at" yaml:"completed_at"`
	
	// Additional metrics
	HTTPRequests int     `json:"http_requests" yaml:"http_requests"`
	CookiesUsed  int     `json:"cookies_used" yaml:"cookies_used"`
	RetryCount   int     `json:"retry_count" yaml:"retry_count"`
}

// Validate checks if the product has all required fields
func (p *Product) Validate() error {
	if p.SKU == "" && p.TCIN == "" {
		return ErrInvalidProduct
	}
	if p.Title == "" {
		return ErrInvalidProduct
	}
	if p.Price.Current <= 0 {
		return ErrInvalidProduct
	}
	return nil
}

// IsAvailable checks if the product is currently available for purchase
func (p *Product) IsAvailable() bool {
	return p.Availability.InStock && !p.Availability.BackOrder
}

// GetBestPrice returns the best available price (sale price if on sale, otherwise current price)
func (p *Product) GetBestPrice() float64 {
	if p.Price.OnSale && p.Price.Sale > 0 {
		return p.Price.Sale
	}
	return p.Price.Current
}

// AddItem adds an item to the cart
func (c *Cart) AddItem(item CartItem) {
	// Check if item already exists, if so update quantity
	for i, existingItem := range c.Items {
		if existingItem.Product.SKU == item.Product.SKU && existingItem.VariantSKU == item.VariantSKU {
			c.Items[i].Quantity += item.Quantity
			c.UpdatedAt = time.Now()
			c.calculateTotals()
			return
		}
	}
	
	// Add new item
	item.AddedAt = time.Now()
	c.Items = append(c.Items, item)
	c.UpdatedAt = time.Now()
	c.calculateTotals()
}

// RemoveItem removes an item from the cart
func (c *Cart) RemoveItem(sku string, variantSKU string) {
	for i, item := range c.Items {
		if item.Product.SKU == sku && item.VariantSKU == variantSKU {
			c.Items = append(c.Items[:i], c.Items[i+1:]...)
			c.UpdatedAt = time.Now()
			c.calculateTotals()
			return
		}
	}
}

// calculateTotals calculates cart totals
func (c *Cart) calculateTotals() {
	c.Subtotal = 0
	for _, item := range c.Items {
		c.Subtotal += item.Product.GetBestPrice() * float64(item.Quantity)
	}
	
	// Basic tax calculation (this should be more sophisticated in production)
	c.Tax = c.Subtotal * 0.0875 // Approximate US sales tax
	
	// Basic shipping calculation (free over $35 for Target)
	if c.Subtotal >= 35.0 {
		c.Shipping = 0
	} else {
		c.Shipping = 5.99
	}
	
	c.Total = c.Subtotal + c.Tax + c.Shipping
}

// IsEmpty checks if the cart is empty
func (c *Cart) IsEmpty() bool {
	return len(c.Items) == 0
}

// GetItemCount returns the total number of items in the cart
func (c *Cart) GetItemCount() int {
	count := 0
	for _, item := range c.Items {
		count += item.Quantity
	}
	return count
}