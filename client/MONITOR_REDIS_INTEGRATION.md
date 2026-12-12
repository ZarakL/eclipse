# Monitor Redis Integration Guide

## Overview

This guide shows how to integrate any Python monitor with Redis pub/sub to broadcast stock alerts to all Eclipse clients.

## Installation

```bash
pip install redis
```

## Integration Steps

### 1. Import Redis

At the top of your monitor file:

```python
import redis
import json
from datetime import datetime
```

### 2. Initialize Redis Client

After your monitor initialization:

```python
# Connect to local Redis
redis_client = redis.Redis(host='localhost', port=6379, decode_responses=True)
```

### 3. Publish Stock Alerts

When you detect stock, publish to the broadcast channel:

```python
def send_stock_alert(tcins, product_names, quantities):
    """Publish stock alert to Redis channel"""
    alert = {
        "tcins": tcins,
        "productNames": product_names,
        "quantities": quantities,
        "timestamp": datetime.now().isoformat(),
        "is_multi_cart": len(tcins) > 1,
        "source": "monitor"
    }

    # Publish to Redis channel (ALL subscribers get this)
    redis_client.publish("stock_alerts:broadcast", json.dumps(alert))
    print(f"✅ Published alert for {tcins} to Redis")
```

## Complete Example

```python
#!/usr/bin/env python3
import redis
import json
import time
from datetime import datetime

# Initialize Redis
redis_client = redis.Redis(host='localhost', port=6379, decode_responses=True)

def send_stock_alert(tcins, product_names, quantities):
    """Publish stock alert to Redis channel"""
    alert = {
        "tcins": tcins if isinstance(tcins, list) else [tcins],
        "productNames": product_names if isinstance(product_names, list) else [product_names],
        "quantities": quantities if isinstance(quantities, list) else [quantities],
        "timestamp": datetime.now().isoformat(),
        "is_multi_cart": len(tcins) > 1 if isinstance(tcins, list) else False,
        "source": "monitor"
    }

    # Publish to Redis
    redis_client.publish("stock_alerts:broadcast", json.dumps(alert))
    print(f"📢 Published alert for {alert['tcins']} to Redis")

# Example monitor loop
def monitor_target_stock():
    while True:
        # Your stock checking logic here
        # When you detect stock:
        tcins = ["12345", "67890"]  # List of TCINs in stock
        product_names = ["Product 1", "Product 2"]
        quantities = [1, 1]

        send_stock_alert(tcins, product_names, quantities)

        time.sleep(5)  # Check every 5 seconds

if __name__ == "__main__":
    print("🚀 Starting Target stock monitor with Redis pub/sub")
    try:
        monitor_target_stock()
    except KeyboardInterrupt:
        print("\n✅ Monitor stopped")
```

## Single Item Alert

For single items:

```python
def send_single_alert(tcin, product_name, quantity=1):
    """Send alert for a single item"""
    send_stock_alert([tcin], [product_name], [quantity])
```

## Multi-Cart Alert

For multi-cart bundles:

```python
def send_multicart_alert(tcins, product_names):
    """Send alert for multiple items (multi-cart)"""
    quantities = [1] * len(tcins)  # Default to 1 each
    send_stock_alert(tcins, product_names, quantities)
```

## Alert Format

The Redis pub/sub channel expects this format:

```json
{
  "tcins": ["12345", "67890"],
  "productNames": ["Product 1", "Product 2"],
  "quantities": [1, 1],
  "timestamp": "2026-01-23T12:00:00",
  "is_multi_cart": true,
  "source": "monitor"
}
```

## Testing

### Test Redis Connection

```python
import redis

redis_client = redis.Redis(host='localhost', port=6379, decode_responses=True)

# Test connection
if redis_client.ping():
    print("✅ Connected to Redis")
else:
    print("❌ Failed to connect to Redis")
```

### Manual Test Alert

```python
# Send a test alert
send_stock_alert(
    ["12345"],
    ["Test Product"],
    [1]
)
```

### Monitor Redis

From terminal:

```bash
# Subscribe to channel and see all alerts
redis-cli
> SUBSCRIBE stock_alerts:broadcast

# Or use MONITOR to see all Redis activity
redis-cli
> MONITOR
```

## Integration with Existing Monitors

### Example 1: TCIN Discovery Monitor

```python
# In target_tcin_monitor.py

def process_new_tcin(self, product):
    """Process a newly discovered TCIN"""
    tcin = product.get('tcin')
    title = product.get('title', 'Unknown')

    # Send alert for new TCIN
    send_stock_alert([tcin], [title], [1])
```

### Example 2: Stock Availability Monitor

```python
# In your stock monitor

def check_stock(tcin):
    """Check if item is in stock"""
    # Your stock checking logic
    if is_in_stock:
        product_name = get_product_name(tcin)
        send_stock_alert([tcin], [product_name], [1])
```

### Example 3: Category Scraper

```python
# In category scraper

def scan_category(category_id):
    """Scan a category for in-stock items"""
    products = fetch_category_products(category_id)

    in_stock_products = [p for p in products if p['available']]

    if in_stock_products:
        tcins = [p['tcin'] for p in in_stock_products]
        names = [p['title'] for p in in_stock_products]
        quantities = [1] * len(tcins)

        send_stock_alert(tcins, names, quantities)
```

## Error Handling

```python
def send_stock_alert(tcins, product_names, quantities):
    """Publish stock alert with error handling"""
    try:
        alert = {
            "tcins": tcins,
            "productNames": product_names,
            "quantities": quantities,
            "timestamp": datetime.now().isoformat(),
            "is_multi_cart": len(tcins) > 1,
            "source": "monitor"
        }

        redis_client.publish("stock_alerts:broadcast", json.dumps(alert))
        print(f"✅ Published alert for {tcins}")

    except redis.ConnectionError as e:
        print(f"❌ Redis connection error: {e}")
        print("   Make sure Redis server is running")

    except Exception as e:
        print(f"❌ Failed to publish alert: {e}")
```

## Best Practices

1. **Always use lists** for tcins, productNames, and quantities (even for single items)
2. **Include timestamp** for debugging and logging
3. **Set is_multi_cart** flag correctly (true if len(tcins) > 1)
4. **Handle Redis errors** gracefully (monitor should continue even if Redis fails)
5. **Log all alerts** for debugging

## Systemd Integration

If running monitor as a service, ensure Redis starts first:

```ini
[Unit]
Description=Target Stock Monitor
After=network.target redis-server.service
Requires=redis-server.service

[Service]
Type=simple
User=ubuntu
WorkingDirectory=/home/ubuntu/monitors
ExecStart=/usr/bin/python3 target_monitor.py
Restart=always
RestartSec=30

[Install]
WantedBy=multi-user.target
```

## Troubleshooting

### Monitor can't connect to Redis

```bash
# Check if Redis is running
sudo systemctl status redis-server

# Test connection
redis-cli ping

# Check Redis logs
sudo journalctl -u redis-server -f
```

### Alerts not received by clients

```bash
# Monitor Redis pub/sub
redis-cli
> SUBSCRIBE stock_alerts:broadcast

# Send test alert from monitor
# You should see it appear in redis-cli
```

### Redis permission errors

```bash
# Check Redis configuration
sudo nano /etc/redis/redis.conf

# Ensure bind is set to localhost
bind 127.0.0.1

# Restart Redis
sudo systemctl restart redis-server
```
