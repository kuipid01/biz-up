package main

import (
	"fmt"

	"github.com/kuipid01/bizup/internal/modules/orders"
)

// seedCustomerSpec defines a customer record to look up or create.
type seedCustomerSpec struct {
	FirstName string
	LastName  string
	Email     string
	Phone     string
	Notes     string
}

// seedOrderItemSpec identifies a variant by SKU and quantity for a seeded order.
type seedOrderItemSpec struct {
	SKU      string
	Quantity int
}

// seedOrderSpec defines one realistic order with pricing, statuses, and age offset.
type seedOrderSpec struct {
	OrderNumber       string
	CustomerPhone     string
	Source            string
	PaymentStatus     orders.PaymentStatus
	FulfillmentStatus orders.FulfillmentStatus
	OrderStatus       orders.OrderStatus
	DiscountMinor     int64
	DeliveryFeeMinor  int64
	TaxMinor          int64
	DaysAgo           int
	Items             []seedOrderItemSpec
}

func defaultSeedCustomers() []seedCustomerSpec {
	return []seedCustomerSpec{
		// Keep existing WhatsApp test customers intact while adding rich named buyers
		{
			FirstName: "Tunde",
			LastName:  "Bakare",
			Email:     "tunde.bakare@example.com",
			Phone:     "+2348012345678",
			Notes:     "Regular Friday grilled croaker & shirt buyer",
		},
		{
			FirstName: "Amina",
			LastName:  "Yusuf",
			Email:     "amina.yusuf@example.com",
			Phone:     "+2348112835593",
			Notes:     "Prefers WhatsApp delivery confirmation",
		},
		{
			FirstName: "Chinedu",
			LastName:  "Okafor",
			Email:     "chinedu.okafor@example.com",
			Phone:     "+2348034419901",
			Notes:     "Bulk seafood platter and drinks customer",
		},
		{
			FirstName: "Folake",
			LastName:  "Adeyemi",
			Email:     "folake.adeyemi@example.com",
			Phone:     "+2348057723104",
			Notes:     "Weekly smoked catfish & salmon order",
		},
		{
			FirstName: "Ibrahim",
			LastName:  "Musa",
			Email:     "ibrahim.musa@example.com",
			Phone:     "+2348091184420",
			Notes:     "Corporate lunch orders in Victoria Island",
		},
		{
			FirstName: "Ngozi",
			LastName:  "Eze",
			Email:     "ngozi.eze@example.com",
			Phone:     "+2347065528812",
			Notes:     "Orders apparel & weekend grill packs",
		},
		{
			FirstName: "Seyi",
			LastName:  "Ogunleye",
			Email:     "seyi.ogunleye@example.com",
			Phone:     "+2348129047733",
			Notes:     "VIP restaurant supplier",
		},
		{
			FirstName: "Kemi",
			LastName:  "Balogun",
			Email:     "kemi.balogun@example.com",
			Phone:     "+2348143309921",
			Notes:     "Pickup orders at Lekki Phase 1",
		},
	}
}

func defaultSeedOrders() []seedOrderSpec {
	orders := []seedOrderSpec{
		{
			OrderNumber:       "ORD-MFB-1001",
			CustomerPhone:     "+2348012345678",
			Source:            "whatsapp",
			PaymentStatus:     orders.PaymentStatusPaid,
			FulfillmentStatus: orders.FulfillmentStatusFulfilled,
			OrderStatus:       orders.OrderStatusCompleted,
			DeliveryFeeMinor:  250000,
			DaysAgo:           24,
			Items: []seedOrderItemSpec{
				{SKU: "MFB-SALM-1KG", Quantity: 1},
				{SKU: "MFB-ZOBO-6PK", Quantity: 1},
			},
		},
		{
			OrderNumber:       "ORD-MFB-1002",
			CustomerPhone:     "+2348112835593",
			Source:            "whatsapp",
			PaymentStatus:     orders.PaymentStatusPaid,
			FulfillmentStatus: orders.FulfillmentStatusFulfilled,
			OrderStatus:       orders.OrderStatusCompleted,
			DeliveryFeeMinor:  200000,
			DaysAgo:           21,
			Items: []seedOrderItemSpec{
				{SKU: "MFB-BLKSH-L", Quantity: 2},
				{SKU: "MFB-CAP-BLK", Quantity: 1},
			},
		},
		{
			OrderNumber:       "ORD-MFB-1003",
			CustomerPhone:     "+2348034419901",
			Source:            "manual",
			PaymentStatus:     orders.PaymentStatusPaid,
			FulfillmentStatus: orders.FulfillmentStatusFulfilled,
			OrderStatus:       orders.OrderStatusCompleted,
			DiscountMinor:     300000,
			DeliveryFeeMinor:  350000,
			DaysAgo:           19,
			Items: []seedOrderItemSpec{
				{SKU: "MFB-BOIL-PARTY", Quantity: 1},
				{SKU: "MFB-GRLC-JUMBO", Quantity: 1},
				{SKU: "MFB-MINT-1L", Quantity: 2},
			},
		},
		{
			OrderNumber:       "ORD-MFB-1004",
			CustomerPhone:     "+2348057723104",
			Source:            "whatsapp",
			PaymentStatus:     orders.PaymentStatusPaid,
			FulfillmentStatus: orders.FulfillmentStatusFulfilled,
			OrderStatus:       orders.OrderStatusCompleted,
			DeliveryFeeMinor:  200000,
			DaysAgo:           17,
			Items: []seedOrderItemSpec{
				{SKU: "MFB-SMK-6PCS", Quantity: 1},
				{SKU: "MFB-RUB-150G", Quantity: 2},
			},
		},
		{
			OrderNumber:       "ORD-MFB-1005",
			CustomerPhone:     "+2348091184420",
			Source:            "storefront",
			PaymentStatus:     orders.PaymentStatusPaid,
			FulfillmentStatus: orders.FulfillmentStatusFulfilled,
			OrderStatus:       orders.OrderStatusCompleted,
			DeliveryFeeMinor:  300000,
			DaysAgo:           15,
			Items: []seedOrderItemSpec{
				{SKU: "MFB-PSALM-2PC", Quantity: 1},
				{SKU: "MFB-PRWN-1KG", Quantity: 1},
			},
		},
		{
			OrderNumber:       "ORD-MFB-1006",
			CustomerPhone:     "+2347065528812",
			Source:            "whatsapp",
			PaymentStatus:     orders.PaymentStatusPaid,
			FulfillmentStatus: orders.FulfillmentStatusFulfilled,
			OrderStatus:       orders.OrderStatusCompleted,
			DeliveryFeeMinor:  200000,
			DaysAgo:           13,
			Items: []seedOrderItemSpec{
				{SKU: "MFB-OXF-BLK-M", Quantity: 1},
				{SKU: "MFB-WHTSH-M", Quantity: 1},
			},
		},
		{
			OrderNumber:       "ORD-MFB-1007",
			CustomerPhone:     "+2348129047733",
			Source:            "manual",
			PaymentStatus:     orders.PaymentStatusPaid,
			FulfillmentStatus: orders.FulfillmentStatusPartial,
			OrderStatus:       orders.OrderStatusProcessing,
			DiscountMinor:     500000,
			DeliveryFeeMinor:  400000,
			DaysAgo:           11,
			Items: []seedOrderItemSpec{
				{SKU: "MFB-CATF-FAM", Quantity: 2},
				{SKU: "MFB-CROAK-3KG", Quantity: 1},
			},
		},
		{
			OrderNumber:       "ORD-MFB-1008",
			CustomerPhone:     "+2348143309921",
			Source:            "storefront",
			PaymentStatus:     orders.PaymentStatusRefunded,
			FulfillmentStatus: orders.FulfillmentStatusUnfulfilled,
			OrderStatus:       orders.OrderStatusCancelled,
			DeliveryFeeMinor:  150000,
			DaysAgo:           10,
			Items: []seedOrderItemSpec{
				{SKU: "MFB-TILA-2KG", Quantity: 1},
			},
		},
		{
			OrderNumber:       "ORD-MFB-1009",
			CustomerPhone:     "+2348012345678",
			Source:            "whatsapp",
			PaymentStatus:     orders.PaymentStatusPaid,
			FulfillmentStatus: orders.FulfillmentStatusFulfilled,
			OrderStatus:       orders.OrderStatusCompleted,
			DeliveryFeeMinor:  200000,
			DaysAgo:           8,
			Items: []seedOrderItemSpec{
				{SKU: "MFB-GRLC-REG", Quantity: 2},
				{SKU: "MFB-ZOBO-500ML", Quantity: 3},
			},
		},
		{
			OrderNumber:       "ORD-MFB-1010",
			CustomerPhone:     "+2348034419901",
			Source:            "whatsapp",
			PaymentStatus:     orders.PaymentStatusPaid,
			FulfillmentStatus: orders.FulfillmentStatusFulfilled,
			OrderStatus:       orders.OrderStatusCompleted,
			DeliveryFeeMinor:  250000,
			DaysAgo:           7,
			Items: []seedOrderItemSpec{
				{SKU: "MFB-HOOD-BLK-L", Quantity: 1},
				{SKU: "MFB-BAG-BRN", Quantity: 1},
			},
		},
		{
			OrderNumber:       "ORD-MFB-1011",
			CustomerPhone:     "+2348057723104",
			Source:            "storefront",
			PaymentStatus:     orders.PaymentStatusPaid,
			FulfillmentStatus: orders.FulfillmentStatusUnfulfilled,
			OrderStatus:       orders.OrderStatusProcessing,
			DeliveryFeeMinor:  200000,
			DaysAgo:           5,
			Items: []seedOrderItemSpec{
				{SKU: "MFB-SNAP-2KG", Quantity: 1},
				{SKU: "MFB-CALA-500G", Quantity: 2},
			},
		},
		{
			OrderNumber:       "ORD-MFB-1012",
			CustomerPhone:     "+2348091184420",
			Source:            "whatsapp",
			PaymentStatus:     orders.PaymentStatusPending,
			FulfillmentStatus: orders.FulfillmentStatusUnfulfilled,
			OrderStatus:       orders.OrderStatusPending,
			DeliveryFeeMinor:  200000,
			DaysAgo:           4,
			Items: []seedOrderItemSpec{
				{SKU: "MFB-PSOU-1L", Quantity: 2},
				{SKU: "MFB-MINT-500ML", Quantity: 4},
			},
		},
		{
			OrderNumber:       "ORD-MFB-1013",
			CustomerPhone:     "+2347065528812",
			Source:            "storefront",
			PaymentStatus:     orders.PaymentStatusPaid,
			FulfillmentStatus: orders.FulfillmentStatusUnfulfilled,
			OrderStatus:       orders.OrderStatusProcessing,
			DeliveryFeeMinor:  250000,
			DaysAgo:           3,
			Items: []seedOrderItemSpec{
				{SKU: "MFB-SNK-43", Quantity: 1},
				{SKU: "MFB-BLKSH-M", Quantity: 2},
			},
		},
		{
			OrderNumber:       "ORD-MFB-1014",
			CustomerPhone:     "+2348129047733",
			Source:            "manual",
			PaymentStatus:     orders.PaymentStatusPending,
			FulfillmentStatus: orders.FulfillmentStatusUnfulfilled,
			OrderStatus:       orders.OrderStatusPending,
			DeliveryFeeMinor:  300000,
			DaysAgo:           2,
			Items: []seedOrderItemSpec{
				{SKU: "MFB-SALM-500G", Quantity: 2},
				{SKU: "MFB-PRWN-500G", Quantity: 2},
				{SKU: "MFB-RUB-300G", Quantity: 1},
			},
		},
		{
			OrderNumber:       "ORD-MFB-1015",
			CustomerPhone:     "+2348112835593",
			Source:            "whatsapp",
			PaymentStatus:     orders.PaymentStatusPaid,
			FulfillmentStatus: orders.FulfillmentStatusFulfilled,
			OrderStatus:       orders.OrderStatusCompleted,
			DeliveryFeeMinor:  150000,
			DaysAgo:           1,
			Items: []seedOrderItemSpec{
				{SKU: "MFB-BLKSH-M", Quantity: 1},
				{SKU: "MFB-CATF-LG", Quantity: 1},
				{SKU: "MFB-ZOBO-500ML", Quantity: 2},
			},
		},
		{
			OrderNumber:       "ORD-MFB-1016",
			CustomerPhone:     "+2348143309921",
			Source:            "whatsapp",
			PaymentStatus:     orders.PaymentStatusPending,
			FulfillmentStatus: orders.FulfillmentStatusUnfulfilled,
			OrderStatus:       orders.OrderStatusPending,
			DeliveryFeeMinor:  200000,
			DaysAgo:           0,
			Items: []seedOrderItemSpec{
				{SKU: "MFB-BOIL-SOLO", Quantity: 1},
				{SKU: "MFB-PSALM-1PC", Quantity: 1},
			},
		},
	}
	return append(orders, analyticsDemoOrders(orders)...)
}

const analyticsDemoOrderCount = 120

func analyticsDemoOrders(templates []seedOrderSpec) []seedOrderSpec {
	customers := defaultSeedCustomers()
	sources := []string{"whatsapp", "storefront", "manual"}
	payments := []orders.PaymentStatus{
		orders.PaymentStatusPaid,
		orders.PaymentStatusPaid,
		orders.PaymentStatusPaid,
		orders.PaymentStatusPending,
		orders.PaymentStatusFailed,
		orders.PaymentStatusRefunded,
	}

	demoOrders := make([]seedOrderSpec, 0, analyticsDemoOrderCount)
	for i := 0; i < analyticsDemoOrderCount; i++ {
		template := templates[(i*7)%len(templates)]
		items := append([]seedOrderItemSpec(nil), template.Items...)
		for itemIndex := range items {
			items[itemIndex].Quantity += (i + itemIndex) % 3
		}

		paymentStatus := payments[i%len(payments)]
		orderStatus := orders.OrderStatusCompleted
		fulfillmentStatus := orders.FulfillmentStatusFulfilled
		switch paymentStatus {
		case orders.PaymentStatusPending:
			orderStatus = orders.OrderStatusPending
			fulfillmentStatus = orders.FulfillmentStatusUnfulfilled
		case orders.PaymentStatusFailed, orders.PaymentStatusRefunded:
			orderStatus = orders.OrderStatusCancelled
			fulfillmentStatus = orders.FulfillmentStatusUnfulfilled
		case orders.PaymentStatusPaid:
			if i%5 == 0 {
				orderStatus = orders.OrderStatusProcessing
				fulfillmentStatus = orders.FulfillmentStatusPartial
			}
		}

		demoOrders = append(demoOrders, seedOrderSpec{
			OrderNumber:       fmt.Sprintf("ORD-DEMO-%04d", i+1),
			CustomerPhone:     customers[i%len(customers)].Phone,
			Source:            sources[i%len(sources)],
			PaymentStatus:     paymentStatus,
			FulfillmentStatus: fulfillmentStatus,
			OrderStatus:       orderStatus,
			DiscountMinor:     template.DiscountMinor,
			DeliveryFeeMinor:  template.DeliveryFeeMinor,
			TaxMinor:          template.TaxMinor,
			DaysAgo:           (i * 13) % 180,
			Items:             items,
		})
	}

	return demoOrders
}
