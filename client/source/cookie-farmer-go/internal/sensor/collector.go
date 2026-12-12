package sensor

import (
	"fmt"
	"math/rand"
	"time"

	"github.com/go-rod/rod"
	"go.uber.org/zap"
)

// Collector handles Shape Security sensor data collection
type Collector struct {
	logger *zap.Logger
}

// SensorData represents collected Shape Security sensor data
type SensorData struct {
	MouseMovements []MouseEvent `json:"mouse_movements"`
	Clicks         []ClickEvent `json:"clicks"`
	Scrolls        []ScrollEvent `json:"scrolls"`
	Keystrokes     []KeyEvent    `json:"keystrokes"`
	Quality        float64       `json:"quality"`
	CollectedAt    time.Time     `json:"collected_at"`
}

type MouseEvent struct {
	X         float64 `json:"x"`
	Y         float64 `json:"y"`
	Timestamp int64   `json:"timestamp"`
}

type ClickEvent struct {
	X         float64 `json:"x"`
	Y         float64 `json:"y"`
	Button    string  `json:"button"`
	Timestamp int64   `json:"timestamp"`
}

type ScrollEvent struct {
	DeltaX    float64 `json:"delta_x"`
	DeltaY    float64 `json:"delta_y"`
	Timestamp int64   `json:"timestamp"`
}

type KeyEvent struct {
	Key       string `json:"key"`
	Timestamp int64  `json:"timestamp"`
}

// NewCollector creates a new sensor data collector
func NewCollector(logger *zap.Logger) *Collector {
	return &Collector{logger: logger}
}

// CollectSensorData simulates natural human behavior and collects sensor data
func (c *Collector) CollectSensorData(page *rod.Page) (*SensorData, error) {
	c.logger.Debug("Starting sensor data collection")

	data := &SensorData{
		MouseMovements: []MouseEvent{},
		Clicks:         []ClickEvent{},
		Scrolls:        []ScrollEvent{},
		Keystrokes:     []KeyEvent{},
		CollectedAt:    time.Now(),
	}

	// Simulate natural mouse movements
	if err := c.simulateMouseMovements(page, data); err != nil {
		return nil, fmt.Errorf("failed to simulate mouse movements: %w", err)
	}

	// Simulate scrolling behavior
	if err := c.simulateScrolling(page, data); err != nil {
		return nil, fmt.Errorf("failed to simulate scrolling: %w", err)
	}

	// Simulate some clicks
	if err := c.simulateClicks(page, data); err != nil {
		return nil, fmt.Errorf("failed to simulate clicks: %w", err)
	}

	// Calculate quality score
	data.Quality = c.calculateQuality(data)

	c.logger.Info("Sensor data collection complete",
		zap.Int("mouse_movements", len(data.MouseMovements)),
		zap.Int("clicks", len(data.Clicks)),
		zap.Int("scrolls", len(data.Scrolls)),
		zap.Float64("quality", data.Quality))

	return data, nil
}

// simulateMouseMovements creates realistic mouse movement patterns
func (c *Collector) simulateMouseMovements(page *rod.Page, data *SensorData) error {
	viewport, err := page.GetWindow()
	if err != nil {
		return err
	}

	width := float64(derefInt(viewport.Width))
	height := float64(derefInt(viewport.Height))

	// Generate 10-20 mouse movements
	numMovements := rand.Intn(11) + 10

	currentX := width / 2
	currentY := height / 2

	for i := 0; i < numMovements; i++ {
		// Calculate next position with some randomness
		targetX := rand.Float64() * width
		targetY := rand.Float64() * height

		// Move in steps for realism
		steps := rand.Intn(8) + 5
		for step := 0; step < steps; step++ {
			// Interpolate position
			t := float64(step) / float64(steps)
			x := currentX + (targetX-currentX)*t
			y := currentY + (targetY-currentY)*t

			// Add slight jitter
			x += (rand.Float64() - 0.5) * 10
			y += (rand.Float64() - 0.5) * 10

			// Move mouse
			page.Mouse.MustMoveTo(x, y)

			// Record event
			data.MouseMovements = append(data.MouseMovements, MouseEvent{
				X:         x,
				Y:         y,
				Timestamp: time.Now().UnixMilli(),
			})

			// Human-like delay between movements
			time.Sleep(time.Duration(rand.Intn(30)+10) * time.Millisecond)
		}

		currentX = targetX
		currentY = targetY

		// Pause between movement sequences
		time.Sleep(time.Duration(rand.Intn(200)+100) * time.Millisecond)
	}

	return nil
}

// simulateScrolling creates realistic scrolling patterns
func (c *Collector) simulateScrolling(page *rod.Page, data *SensorData) error {
	// Perform 3-6 scroll actions
	numScrolls := rand.Intn(4) + 3

	for i := 0; i < numScrolls; i++ {
		// Random scroll amount (positive = down, negative = up)
		deltaY := float64(rand.Intn(400) + 100)
		if rand.Float64() < 0.2 {
			// 20% chance to scroll up
			deltaY = -deltaY
		}

		// Perform scroll
		err := page.Mouse.Scroll(0, deltaY, 10)
		if err != nil {
			return err
		}

		// Record event
		data.Scrolls = append(data.Scrolls, ScrollEvent{
			DeltaX:    0,
			DeltaY:    deltaY,
			Timestamp: time.Now().UnixMilli(),
		})

		// Human-like delay between scrolls
		time.Sleep(time.Duration(rand.Intn(600)+300) * time.Millisecond)
	}

	return nil
}

// simulateClicks creates realistic click patterns
func (c *Collector) simulateClicks(page *rod.Page, data *SensorData) error {
	viewport, err := page.GetWindow()
	if err != nil {
		return err
	}

	width := float64(derefInt(viewport.Width))
	height := float64(derefInt(viewport.Height))

	// Perform 1-3 clicks
	numClicks := rand.Intn(3) + 1

	for i := 0; i < numClicks; i++ {
		// Random click position
		x := rand.Float64() * width
		y := rand.Float64() * height

		// Move to position first
		page.Mouse.MustMoveTo(x, y)
		time.Sleep(time.Duration(rand.Intn(100)+50) * time.Millisecond)

		// Click
		page.Mouse.MustClick("left")

		// Record event
		data.Clicks = append(data.Clicks, ClickEvent{
			X:         x,
			Y:         y,
			Button:    "left",
			Timestamp: time.Now().UnixMilli(),
		})

		// Human-like delay between clicks
		time.Sleep(time.Duration(rand.Intn(800)+400) * time.Millisecond)
	}

	return nil
}

// calculateQuality calculates a quality score based on sensor data
func (c *Collector) calculateQuality(data *SensorData) float64 {
	score := 0.0

	// Base score
	score += 0.4

	// Mouse movements contribute to quality
	if len(data.MouseMovements) > 10 {
		score += 0.2
	}
	if len(data.MouseMovements) > 20 {
		score += 0.1
	}

	// Clicks contribute
	if len(data.Clicks) > 0 {
		score += 0.15
	}

	// Scrolls contribute
	if len(data.Scrolls) > 2 {
		score += 0.15
	}

	// Cap at 1.0
	if score > 1.0 {
		score = 1.0
	}

	return score
}

// derefInt safely dereferences an int pointer
func derefInt(i *int) int {
	if i == nil {
		return 0
	}
	return *i
}
