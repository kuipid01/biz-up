package main

// seedCategorySpec describes a business category and its initial attribute schema.
type seedCategorySpec struct {
	Key        string
	Name       string
	Attributes []seedAttributeSpec
}

// seedAttributeSpec defines one merchant category attribute definition.
type seedAttributeSpec struct {
	Key       string
	Label     string
	ValueType string
	Required  bool
	Unit      string
}

// seedVariantSpec defines one purchasable SKU variant under a seeded product.
type seedVariantSpec struct {
	SKU              string
	Barcode          string
	NormalPriceMinor int64 // Price in minor currency units (e.g. NGN kobo: 100 = 1 Naira)
	Options          map[string]any
	Attributes       map[string]any
	Images           []string
}

// seedProductSpec defines one catalogue product and its variants.
type seedProductSpec struct {
	CategoryKey string
	Title       string
	Description string
	Attributes  map[string]any
	Images      []string
	Variants    []seedVariantSpec
}

// Verified HTTP 200 Unsplash image URLs used across the seeded catalogue.
const (
	imgWhiteTShirt  = "https://images.unsplash.com/photo-1521572267360-ee0c2909d518?auto=format&fit=crop&w=900&q=80"
	imgBlackTShirt  = "https://images.unsplash.com/photo-1583743814966-8936f5b7be1a?auto=format&fit=crop&w=900&q=80"
	imgBlackTeeAlt  = "https://images.unsplash.com/photo-1503341504253-dff4815485f1?auto=format&fit=crop&w=900&q=80"
	imgButtonShirt  = "https://images.unsplash.com/photo-1602810318383-e386cc2a3ccf?auto=format&fit=crop&w=900&q=80"
	imgHoodie       = "https://images.unsplash.com/photo-1556821840-3a63f95609a7?auto=format&fit=crop&w=900&q=80"
	imgHoodieAlt    = "https://images.unsplash.com/photo-1556905055-8f358a7a47b2?auto=format&fit=crop&w=900&q=80"
	imgCap          = "https://images.unsplash.com/photo-1588850561407-ed78c282e89b?auto=format&fit=crop&w=900&q=80"
	imgSneakers     = "https://images.unsplash.com/photo-1542291026-7eec264c27ff?auto=format&fit=crop&w=900&q=80"
	imgLeatherBag   = "https://images.unsplash.com/photo-1548036328-c9fa89d128fa?auto=format&fit=crop&w=900&q=80"
	imgApparelRack  = "https://images.unsplash.com/photo-1523381210434-271e8be1f52b?auto=format&fit=crop&w=900&q=80"
	imgFreshSalmon  = "https://images.unsplash.com/photo-1519708227418-c8fd9a32b7a2?auto=format&fit=crop&w=900&q=80"
	imgGrilledFish  = "https://images.unsplash.com/photo-1534422298391-e4f8c172dddb?auto=format&fit=crop&w=900&q=80"
	imgSalmonFillet = "https://images.unsplash.com/photo-1467003909585-2f8a72700288?auto=format&fit=crop&w=900&q=80"
	imgPrawns       = "https://images.unsplash.com/photo-1565680018434-b513d5e5fd47?auto=format&fit=crop&w=900&q=80"
	imgSeafoodDish  = "https://images.unsplash.com/photo-1559737558-2f5a35f4523b?auto=format&fit=crop&w=900&q=80"
	imgFishMarket   = "https://images.unsplash.com/photo-1544943910-4c1dc44aab44?auto=format&fit=crop&w=900&q=80"
	imgSpices       = "https://images.unsplash.com/photo-1596040033229-a9821ebd058d?auto=format&fit=crop&w=900&q=80"
	imgChiliPepper  = "https://images.unsplash.com/photo-1583119022894-919a68a3d0e3?auto=format&fit=crop&w=900&q=80"
	imgColdDrink    = "https://images.unsplash.com/photo-1513558161293-cdaf765ed2fd?auto=format&fit=crop&w=900&q=80"
	imgHibiscus     = "https://images.unsplash.com/photo-1544145945-f90425340c7e?auto=format&fit=crop&w=900&q=80"
	imgPlatter      = "https://images.unsplash.com/photo-1504674900247-0877df9cc836?auto=format&fit=crop&w=900&q=80"
	imgBBQGrill     = "https://images.unsplash.com/photo-1555939594-58d7cb561ad1?auto=format&fit=crop&w=900&q=80"
)

func defaultSeedCategories() []seedCategorySpec {
	return []seedCategorySpec{
		{
			Key:  "fresh_fish",
			Name: "Fresh & Frozen Fish",
			Attributes: []seedAttributeSpec{
				{Key: "origin", Label: "Origin", ValueType: "string"},
				{Key: "storage", Label: "Storage", ValueType: "string"},
			},
		},
		{
			Key:  "shellfish_prawns",
			Name: "Shellfish & Prawns",
			Attributes: []seedAttributeSpec{
				{Key: "origin", Label: "Origin", ValueType: "string"},
				{Key: "storage", Label: "Storage", ValueType: "string"},
			},
		},
		{
			Key:  "grilled_meals",
			Name: "Grilled & Ready Meals",
			Attributes: []seedAttributeSpec{
				{Key: "spice_level", Label: "Spice Level", ValueType: "string"},
				{Key: "prep_time", Label: "Prep Time", ValueType: "string"},
			},
		},
		{
			Key:  "spices_drinks",
			Name: "Marinades, Spices & Drinks",
			Attributes: []seedAttributeSpec{
				{Key: "dietary", Label: "Dietary Note", ValueType: "string"},
			},
		},
		{
			Key:  "apparel_merch",
			Name: "Apparel & Store Merch",
			Attributes: []seedAttributeSpec{
				{Key: "material", Label: "Material", ValueType: "string"},
				{Key: "fit", Label: "Fit", ValueType: "string"},
			},
		},
	}
}

func defaultSeedProducts() []seedProductSpec {
	return []seedProductSpec{
		// --- Fresh & Frozen Fish ---
		{
			CategoryKey: "fresh_fish",
			Title:       "Atlantic Salmon Fillet",
			Description: "Sushi-grade fresh Atlantic salmon portions, skin-on and vacuum-sealed for peak freshness.",
			Attributes:  map[string]any{"origin": "Norway", "storage": "Chilled 0-4C"},
			Images:      []string{imgFreshSalmon, imgSalmonFillet},
			Variants: []seedVariantSpec{
				{
					SKU:              "MFB-SALM-500G",
					Barcode:          "615000100101",
					NormalPriceMinor: 1650000, // NGN 16,500
					Options:          map[string]any{"weight": "500g", "cut": "Fillet"},
					Attributes:       map[string]any{"origin": "Norway", "storage": "Chilled 0-4C"},
					Images:           []string{imgFreshSalmon},
				},
				{
					SKU:              "MFB-SALM-1KG",
					Barcode:          "615000100102",
					NormalPriceMinor: 3150000, // NGN 31,500
					Options:          map[string]any{"weight": "1kg", "cut": "Whole Side"},
					Attributes:       map[string]any{"origin": "Norway", "storage": "Chilled 0-4C"},
					Images:           []string{imgSalmonFillet},
				},
			},
		},
		{
			CategoryKey: "fresh_fish",
			Title:       "Fresh Live Point & Kill Catfish",
			Description: "Farm-raised Nigerian Clarias catfish cleaned, gutted, and cut to your preferred portions.",
			Attributes:  map[string]any{"origin": "Ogun State", "storage": "Fresh / Iced"},
			Images:      []string{imgFishMarket},
			Variants: []seedVariantSpec{
				{
					SKU:              "MFB-CATF-MED",
					Barcode:          "615000100201",
					NormalPriceMinor: 650000, // NGN 6,500
					Options:          map[string]any{"size": "Medium (1.2kg)", "prep": "Whole Cleaned"},
					Images:           []string{imgFishMarket},
				},
				{
					SKU:              "MFB-CATF-LG",
					Barcode:          "615000100202",
					NormalPriceMinor: 950000, // NGN 9,500
					Options:          map[string]any{"size": "Jumbo (2kg)", "prep": "Steaks"},
					Images:           []string{imgFishMarket},
				},
				{
					SKU:              "MFB-CATF-FAM",
					Barcode:          "615000100203",
					NormalPriceMinor: 2400000, // NGN 24,000
					Options:          map[string]any{"size": "Family Pack (5kg)", "prep": "Cut & Seasoned"},
					Images:           []string{imgFishMarket},
				},
			},
		},
		{
			CategoryKey: "fresh_fish",
			Title:       "Kiln Smoked Catfish",
			Description: "Slow-smoked organic catfish dried cleanly in an enclosed kiln with zero sand and rich aroma.",
			Attributes:  map[string]any{"origin": "Epe, Lagos", "storage": "Dry / Pantry"},
			Images:      []string{imgBBQGrill, imgGrilledFish},
			Variants: []seedVariantSpec{
				{
					SKU:              "MFB-SMK-3PCS",
					NormalPriceMinor: 850000, // NGN 8,500
					Options:          map[string]any{"pack": "3 Whole Pieces"},
					Images:           []string{imgBBQGrill},
				},
				{
					SKU:              "MFB-SMK-6PCS",
					NormalPriceMinor: 1600000, // NGN 16,000
					Options:          map[string]any{"pack": "6 Whole Pieces"},
					Images:           []string{imgGrilledFish},
				},
			},
		},
		{
			CategoryKey: "fresh_fish",
			Title:       "Wild Caught Red Snapper",
			Description: "Firm white-flesh red snapper freshly landed, scaled, and ready for grilling or pepper soup.",
			Attributes:  map[string]any{"origin": "Lagos Coast", "storage": "Iced Fresh"},
			Images:      []string{imgFishMarket, imgGrilledFish},
			Variants: []seedVariantSpec{
				{
					SKU:              "MFB-SNAP-1KG",
					NormalPriceMinor: 1150000, // NGN 11,500
					Options:          map[string]any{"weight": "1kg", "prep": "Scaled & Gutted"},
					Images:           []string{imgFishMarket},
				},
				{
					SKU:              "MFB-SNAP-2KG",
					NormalPriceMinor: 2150000, // NGN 21,500
					Options:          map[string]any{"weight": "2kg", "prep": "Whole"},
					Images:           []string{imgGrilledFish},
				},
			},
		},
		{
			CategoryKey: "fresh_fish",
			Title:       "Cleaned Silver Croaker Fish",
			Description: "Popular coastal croaker fish, sweet and tender, cleaned and packed per kilogram.",
			Attributes:  map[string]any{"origin": "Atlantic Coast", "storage": "Frozen -18C"},
			Images:      []string{imgGrilledFish},
			Variants: []seedVariantSpec{
				{
					SKU:              "MFB-CROAK-1KG",
					NormalPriceMinor: 920000, // NGN 9,200
					Options:          map[string]any{"weight": "1kg", "cut": "Butterfly"},
					Images:           []string{imgGrilledFish},
				},
				{
					SKU:              "MFB-CROAK-3KG",
					NormalPriceMinor: 2600000, // NGN 26,000
					Options:          map[string]any{"weight": "3kg Carton", "cut": "Whole"},
					Images:           []string{imgGrilledFish},
				},
			},
		},
		{
			CategoryKey: "fresh_fish",
			Title:       "Whole Cleaned Tilapia",
			Description: "Sweet farm-fresh tilapia scaled and scored cleanly for frying or oven roasting.",
			Attributes:  map[string]any{"origin": "Ibadan", "storage": "Frozen -18C"},
			Images:      []string{imgFreshSalmon, imgFishMarket},
			Variants: []seedVariantSpec{
				{
					SKU:              "MFB-TILA-1KG",
					NormalPriceMinor: 580000, // NGN 5,800
					Options:          map[string]any{"weight": "1kg (2 Fish)"},
					Images:           []string{imgFreshSalmon},
				},
				{
					SKU:              "MFB-TILA-2KG",
					NormalPriceMinor: 1100000, // NGN 11,000
					Options:          map[string]any{"weight": "2kg (4 Fish)"},
					Images:           []string{imgFishMarket},
				},
			},
		},

		// --- Shellfish & Prawns ---
		{
			CategoryKey: "shellfish_prawns",
			Title:       "Jumbo Tiger Prawns",
			Description: "Large wild tiger prawns deveined and flash-frozen with heads on or tail-on options.",
			Attributes:  map[string]any{"origin": "Niger Delta", "storage": "Frozen -18C"},
			Images:      []string{imgPrawns, imgSeafoodDish},
			Variants: []seedVariantSpec{
				{
					SKU:              "MFB-PRWN-500G",
					NormalPriceMinor: 1450000, // NGN 14,500
					Options:          map[string]any{"weight": "500g", "style": "Shell-On"},
					Images:           []string{imgPrawns},
				},
				{
					SKU:              "MFB-PRWN-1KG",
					NormalPriceMinor: 2750000, // NGN 27,500
					Options:          map[string]any{"weight": "1kg", "style": "Peeled & Deveined"},
					Images:           []string{imgSeafoodDish},
				},
			},
		},
		{
			CategoryKey: "shellfish_prawns",
			Title:       "Garlic Butter Calamari Rings",
			Description: "Tender cleaned squid rings ready for quick stir-fry, grill, or crispy calamari.",
			Attributes:  map[string]any{"origin": "Coastal Catch", "storage": "Frozen -18C"},
			Images:      []string{imgSeafoodDish, imgPlatter},
			Variants: []seedVariantSpec{
				{
					SKU:              "MFB-CALA-500G",
					NormalPriceMinor: 980000, // NGN 9,800
					Options:          map[string]any{"weight": "500g"},
					Images:           []string{imgSeafoodDish},
				},
				{
					SKU:              "MFB-CALA-1KG",
					NormalPriceMinor: 1850000, // NGN 18,500
					Options:          map[string]any{"weight": "1kg"},
					Images:           []string{imgPlatter},
				},
			},
		},
		{
			CategoryKey: "shellfish_prawns",
			Title:       "Mixed Seafood Boil Pack",
			Description: "Chef-curated seafood medley featuring prawns, crab clusters, mussels, and sweet corn.",
			Attributes:  map[string]any{"origin": "Lagos Hub", "storage": "Frozen -18C"},
			Images:      []string{imgPlatter, imgPrawns},
			Variants: []seedVariantSpec{
				{
					SKU:              "MFB-BOIL-SOLO",
					NormalPriceMinor: 1950000, // NGN 19,500
					Options:          map[string]any{"pack": "Solo Box (1-2 Persons)"},
					Images:           []string{imgPlatter},
				},
				{
					SKU:              "MFB-BOIL-PARTY",
					NormalPriceMinor: 3800000, // NGN 38,000
					Options:          map[string]any{"pack": "Party Tray (4-5 Persons)"},
					Images:           []string{imgPrawns},
				},
			},
		},

		// --- Grilled & Ready Meals ---
		{
			CategoryKey: "grilled_meals",
			Title:       "Charcoal Grilled Croaker Platter",
			Description: "Whole spiced croaker grilled over charcoal, served hot with bole, yam fries, and pepper sauce.",
			Attributes:  map[string]any{"spice_level": "Medium Hot", "prep_time": "25 mins"},
			Images:      []string{imgGrilledFish, imgBBQGrill},
			Variants: []seedVariantSpec{
				{
					SKU:              "MFB-GRLC-REG",
					NormalPriceMinor: 1350000, // NGN 13,500
					Options:          map[string]any{"size": "Regular", "spice": "Mild"},
					Images:           []string{imgGrilledFish},
				},
				{
					SKU:              "MFB-GRLC-JUMBO",
					NormalPriceMinor: 1850000, // NGN 18,500
					Options:          map[string]any{"size": "Jumbo", "spice": "Extra Spicy"},
					Images:           []string{imgBBQGrill},
				},
			},
		},
		{
			CategoryKey: "grilled_meals",
			Title:       "Herb-Crusted Pan Seared Salmon",
			Description: "Fresh salmon fillet seared in garlic herb butter with roasted baby potatoes and lemon.",
			Attributes:  map[string]any{"spice_level": "Mild", "prep_time": "20 mins"},
			Images:      []string{imgSalmonFillet, imgPlatter},
			Variants: []seedVariantSpec{
				{
					SKU:              "MFB-PSALM-1PC",
					NormalPriceMinor: 2250000, // NGN 22,500
					Options:          map[string]any{"portion": "Single Fillet + Sides"},
					Images:           []string{imgSalmonFillet},
				},
				{
					SKU:              "MFB-PSALM-2PC",
					NormalPriceMinor: 4200000, // NGN 42,000
					Options:          map[string]any{"portion": "Double Fillet Feast"},
					Images:           []string{imgPlatter},
				},
			},
		},
		{
			CategoryKey: "grilled_meals",
			Title:       "Spicy Catfish Pepper Soup Bowl",
			Description: "Aromatic Nigerian catfish pepper soup simmered with uziza, calabash nutmeg, and fresh scent leaf.",
			Attributes:  map[string]any{"spice_level": "Hot", "prep_time": "20 mins"},
			Images:      []string{imgPlatter, imgChiliPepper},
			Variants: []seedVariantSpec{
				{
					SKU:              "MFB-PSOU-500ML",
					NormalPriceMinor: 750000, // NGN 7,500
					Options:          map[string]any{"bowl": "Regular 500ml"},
					Images:           []string{imgPlatter},
				},
				{
					SKU:              "MFB-PSOU-1L",
					NormalPriceMinor: 1400000, // NGN 14,000
					Options:          map[string]any{"bowl": "Family 1 Litre"},
					Images:           []string{imgChiliPepper},
				},
			},
		},

		// --- Marinades, Spices & Drinks ---
		{
			CategoryKey: "spices_drinks",
			Title:       "Signature Fish & Seafood Rub",
			Description: "Smoky suya-inspired herb and chili seasoning blend crafted for grilled fish and prawns.",
			Attributes:  map[string]any{"dietary": "No MSG / Natural"},
			Images:      []string{imgSpices, imgChiliPepper},
			Variants: []seedVariantSpec{
				{
					SKU:              "MFB-RUB-150G",
					NormalPriceMinor: 350000, // NGN 3,500
					Options:          map[string]any{"jar": "150g Glass Jar", "heat": "Classic Mild"},
					Images:           []string{imgSpices},
				},
				{
					SKU:              "MFB-RUB-300G",
					NormalPriceMinor: 620000, // NGN 6,200
					Options:          map[string]any{"jar": "300g Chef Tub", "heat": "Fiery Scotch Bonnet"},
					Images:           []string{imgChiliPepper},
				},
			},
		},
		{
			CategoryKey: "spices_drinks",
			Title:       "Chilled Pineapple Zobo Infusion",
			Description: "Freshly brewed hibiscus flower drink infused with sweet pineapple, ginger, and clove.",
			Attributes:  map[string]any{"dietary": "No Refined Sugar"},
			Images:      []string{imgHibiscus, imgColdDrink},
			Variants: []seedVariantSpec{
				{
					SKU:              "MFB-ZOBO-500ML",
					NormalPriceMinor: 180000, // NGN 1,800
					Options:          map[string]any{"bottle": "500ml Bottle"},
					Images:           []string{imgHibiscus},
				},
				{
					SKU:              "MFB-ZOBO-6PK",
					NormalPriceMinor: 980000, // NGN 9,800
					Options:          map[string]any{"bottle": "6 x 500ml Pack"},
					Images:           []string{imgColdDrink},
				},
			},
		},
		{
			CategoryKey: "spices_drinks",
			Title:       "Fresh Mint Citrus Cooler",
			Description: "Refreshing cold-pressed lime, lemon, and garden mint beverage bottled daily.",
			Attributes:  map[string]any{"dietary": "100% Vegan"},
			Images:      []string{imgColdDrink},
			Variants: []seedVariantSpec{
				{
					SKU:              "MFB-MINT-500ML",
					NormalPriceMinor: 200000, // NGN 2,000
					Options:          map[string]any{"bottle": "500ml Chilled"},
					Images:           []string{imgColdDrink},
				},
				{
					SKU:              "MFB-MINT-1L",
					NormalPriceMinor: 380000, // NGN 3,800
					Options:          map[string]any{"bottle": "1L Family Jug"},
					Images:           []string{imgColdDrink},
				},
			},
		},

		// --- Apparel & Store Merch (supports shirt/hoodie/merch queries too) ---
		{
			CategoryKey: "apparel_merch",
			Title:       "Classic Black Cotton Shirt",
			Description: "Soft 240gsm combed cotton black crewneck t-shirt with breathable tailored fit for everyday wear.",
			Attributes:  map[string]any{"material": "100% Combed Cotton", "fit": "Regular Fit"},
			Images:      []string{imgBlackTShirt, imgBlackTeeAlt},
			Variants: []seedVariantSpec{
				{
					SKU:              "MFB-BLKSH-S",
					NormalPriceMinor: 1450000, // NGN 14,500
					Options:          map[string]any{"color": "Black", "size": "S"},
					Images:           []string{imgBlackTShirt},
				},
				{
					SKU:              "MFB-BLKSH-M",
					NormalPriceMinor: 1450000, // NGN 14,500
					Options:          map[string]any{"color": "Black", "size": "M"},
					Images:           []string{imgBlackTShirt},
				},
				{
					SKU:              "MFB-BLKSH-L",
					NormalPriceMinor: 1500000, // NGN 15,000
					Options:          map[string]any{"color": "Black", "size": "L"},
					Images:           []string{imgBlackTeeAlt},
				},
				{
					SKU:              "MFB-BLKSH-XL",
					NormalPriceMinor: 1550000, // NGN 15,500
					Options:          map[string]any{"color": "Black", "size": "XL"},
					Images:           []string{imgBlackTeeAlt},
				},
			},
		},
		{
			CategoryKey: "apparel_merch",
			Title:       "Black Oxford Button-Down Shirt",
			Description: "Crisp black and charcoal long-sleeve casual button-down shirt suitable for work or weekend outings.",
			Attributes:  map[string]any{"material": "Oxford Cotton", "fit": "Tailored Slim"},
			Images:      []string{imgButtonShirt, imgApparelRack},
			Variants: []seedVariantSpec{
				{
					SKU:              "MFB-OXF-BLK-M",
					NormalPriceMinor: 2450000, // NGN 24,500
					Options:          map[string]any{"color": "Black", "size": "M"},
					Images:           []string{imgButtonShirt},
				},
				{
					SKU:              "MFB-OXF-BLK-L",
					NormalPriceMinor: 2450000, // NGN 24,500
					Options:          map[string]any{"color": "Black", "size": "L"},
					Images:           []string{imgButtonShirt},
				},
				{
					SKU:              "MFB-OXF-WHT-L",
					NormalPriceMinor: 2450000, // NGN 24,500
					Options:          map[string]any{"color": "White", "size": "L"},
					Images:           []string{imgApparelRack},
				},
			},
		},
		{
			CategoryKey: "apparel_merch",
			Title:       "Essential White Crewneck Shirt",
			Description: "Clean heavyweight white cotton shirt with reinforced collar ribbing and soft pre-shrunk finish.",
			Attributes:  map[string]any{"material": "100% Organic Cotton", "fit": "Relaxed"},
			Images:      []string{imgWhiteTShirt},
			Variants: []seedVariantSpec{
				{
					SKU:              "MFB-WHTSH-M",
					NormalPriceMinor: 1350000, // NGN 13,500
					Options:          map[string]any{"color": "White", "size": "M"},
					Images:           []string{imgWhiteTShirt},
				},
				{
					SKU:              "MFB-WHTSH-L",
					NormalPriceMinor: 1350000, // NGN 13,500
					Options:          map[string]any{"color": "White", "size": "L"},
					Images:           []string{imgWhiteTShirt},
				},
			},
		},
		{
			CategoryKey: "apparel_merch",
			Title:       "Heavyweight Fleece Hoodie",
			Description: "Warm brushed-fleece pullover hoodie with double-lined hood and roomy front kangaroo pocket.",
			Attributes:  map[string]any{"material": "80% Cotton / 20% Fleece", "fit": "Boxy Fit"},
			Images:      []string{imgHoodie, imgHoodieAlt},
			Variants: []seedVariantSpec{
				{
					SKU:              "MFB-HOOD-BLK-L",
					NormalPriceMinor: 3200000, // NGN 32,000
					Options:          map[string]any{"color": "Black", "size": "L"},
					Images:           []string{imgHoodie},
				},
				{
					SKU:              "MFB-HOOD-GRY-M",
					NormalPriceMinor: 3200000, // NGN 32,000
					Options:          map[string]any{"color": "Heather Grey", "size": "M"},
					Images:           []string{imgHoodieAlt},
				},
			},
		},
		{
			CategoryKey: "apparel_merch",
			Title:       "Minimalist Cap & Tote Bundle",
			Description: "Everyday cotton twill baseball cap paired with a sturdy leather-trimmed carry bag.",
			Attributes:  map[string]any{"material": "Cotton Twill & Leather", "fit": "One Size"},
			Images:      []string{imgCap, imgLeatherBag, imgSneakers},
			Variants: []seedVariantSpec{
				{
					SKU:              "MFB-CAP-BLK",
					NormalPriceMinor: 950000, // NGN 9,500
					Options:          map[string]any{"item": "Black Baseball Cap"},
					Images:           []string{imgCap},
				},
				{
					SKU:              "MFB-BAG-BRN",
					NormalPriceMinor: 4500000, // NGN 45,000
					Options:          map[string]any{"item": "Leather Crossbody Bag"},
					Images:           []string{imgLeatherBag},
				},
				{
					SKU:              "MFB-SNK-43",
					NormalPriceMinor: 5200000, // NGN 52,000
					Options:          map[string]any{"item": "Street Runner Sneakers", "size": "EU 43"},
					Images:           []string{imgSneakers},
				},
			},
		},
	}
}
