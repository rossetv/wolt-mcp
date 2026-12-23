package devwolt

import (
	"fmt"
	"strings"
)

// The made-up Helsinki world the server answers from. Nothing here exists.
const (
	userID    = "2c1432543ea69e3d9e17e790"
	addressID = "927c76a4ada7c8ed0fa75d89"
	cardID    = "b540271217ffaf7e498eea3899c144bc"
	bagID     = "4d6b8e02f1a97c35e8d0b246"

	orderMinimum = 1000 // minor units; a basket below it pays the small order fee
	deliveryFee  = 249
	serviceFee   = 99
	smallFee     = 150
	bagFee       = 10
)

type store struct {
	id, slug, name string
	items          []item
}

type item struct {
	id, name    string
	price       int64
	original    int64 // 0 when not on offer
	unitInfo    string
	stock       int // 0 means out of stock
	maxQty      int
	permille    int
	ageLimit    int
	perKg       int64 // price per kg when sold by weight
	gramsStep   int
	byPiece     bool // bought by the piece, each of gramsStep
	groups      []group
	categoryID  string
	description string
}

// group is one set of choices on a dish.
type group struct {
	id, optionID string // id binds the group to the dish and is what a basket names; the values are under optionID
	name, kind   string
	def          string // Wolt names a default on every group, preselected or not
	min, max     int
	single, free int      // how often one value may be taken, and how many picks cost nothing
	onlyWith     []string // the group is shown only when one of these values is chosen
	values       []value
}

type value struct {
	id, name string
	price    int64
}

var stores = []store{
	{id: "8103c4446a50ecfeeda48265", slug: "northside-market", name: "Northside Market", items: []item{
		{id: "975728d07beab410c9a8a69b", name: "Red apples, kg", price: 329, original: 369, stock: 17000, perKg: 329, gramsStep: 100, categoryID: "c8e0a7e12618797ede44eb40"},
		{id: "6b1f0d94c27e83a5f1d9063e", name: "Whole chicken, kg", price: 695, stock: 40, perKg: 695, gramsStep: 900, byPiece: true, categoryID: "d17c5e90a3b8426f9e01c4d2"},
		{id: "38c97565b7f874e87725a726", name: "Apple juice 1 l", price: 249, stock: 0, categoryID: "9365647afa7ab1d9680a9965"},
		{id: "8d3adf81d8bd50a1bfaf646f", name: "Whole milk 1 l", price: 149, original: 169, stock: 120, maxQty: 10, categoryID: "be2d98d442f85c9fb2b4a7f5"},
		{id: "5e7d0e5b5d71701d3c17a4ee", name: "Ruisleipä, 400 g", price: 275, stock: 35, unitInfo: "400 g", categoryID: "44b7680fb359175c3e9fdb24", description: "Tumma ruisleipä."},
		{id: "8d1a791cf21e2e59e70053d3", name: "Build-your-own salad bowl", price: 790, stock: 12, categoryID: "f43fd7be002e16939d4aa280", groups: saladGroups()},
		{id: "a4f1c92e7b0d4e6f8a315c07", name: "Double burger combo", price: 430000, stock: 20, categoryID: "f43fd7be002e16939d4aa280", groups: comboGroups()},
		{id: "b27d0a5c9e1f4836b5c4d918", name: "Rice bowl bundle", price: 329000, stock: 20, categoryID: "f43fd7be002e16939d4aa280", groups: bundleGroups()},
	}},
	{id: "415423f56be2c870389b5259", slug: "corner-grocer", name: "Corner Grocer", items: []item{
		{id: "3067f7b51f1016be633e471e", name: "Lager beer 0.5 l can", price: 189, stock: 240, maxQty: 24, permille: 47, ageLimit: 18, categoryID: "9365647afa7ab1d9680a9965"},
		{id: "0f6c1e2b9a8d47c3b5e1a2d4", name: "Sparkling water 0.5 l", price: 99, stock: 300, categoryID: "9365647afa7ab1d9680a9965"},
	}},
}

func saladGroups() []group {
	return []group{
		{id: "5a0e17c3d94b4f2a8c61e0b7", optionID: "c107a6a8aa2ef309a6548f1e", name: "Base", kind: "choice", def: "f55218d49072df6c6ccbfb02", min: 1, max: 1, single: 1, values: []value{
			{"f55218d49072df6c6ccbfb02", "Mixed greens", 0}, {"7c544d067e580a156b71fdfa", "Quinoa", 100}}},
		{id: "e3b86d0f12a947c5b9d4a623", optionID: "30168b23c6c0d7edf672bad2", name: "Toppings", kind: "multi_choice", def: "730531f8cf5dc4722acf2c51", max: 3, single: 1, values: []value{
			{"730531f8cf5dc4722acf2c51", "Cherry tomatoes", 50}, {"88c0a6ea5faa3d99797dc521", "Feta", 80}, {"adf65d9f888c7c62a338fb3a", "Olives", 60}}},
	}
}

func comboGroups() []group {
	return []group{
		{id: "1d90f4a2c7e34b58a0c6d201", optionID: "7a31c0e5b9d24f86a1e5c301", name: "Choose your burger", kind: "choice", def: "c0b1a2d3e4f5061728394a01", min: 1, max: 1, single: 1, values: []value{
			{"c0b1a2d3e4f5061728394a01", "Double beef burger", 0}}},
		{id: "1d90f4a2c7e34b58a0c6d202", optionID: "7a31c0e5b9d24f86a1e5c302", name: "Choose a side", kind: "choice", def: "c0b1a2d3e4f5061728394a02", min: 1, max: 1, single: 1, values: []value{
			{"c0b1a2d3e4f5061728394a02", "French fries", 0}, {"c0b1a2d3e4f5061728394a03", "Country potatoes", 26000}}},
		{id: "1d90f4a2c7e34b58a0c6d203", optionID: "7a31c0e5b9d24f86a1e5c303", name: "Choose a side", kind: "choice", def: "c0b1a2d3e4f5061728394a04", min: 1, max: 1, single: 1, values: []value{
			{"c0b1a2d3e4f5061728394a04", "Cola", 0}, {"c0b1a2d3e4f5061728394a05", "Sprite", 0}, {"c0b1a2d3e4f5061728394a06", "Fanta", 0}}},
		{id: "1d90f4a2c7e34b58a0c6d204", optionID: "7a31c0e5b9d24f86a1e5c304", name: "Choose a side", kind: "choice", def: "c0b1a2d3e4f5061728394a07", min: 1, max: 1, single: 1, values: []value{
			{"c0b1a2d3e4f5061728394a07", "Ketchup", 0}, {"c0b1a2d3e4f5061728394a08", "Mayonnaise", 0}}},
		{id: "1d90f4a2c7e34b58a0c6d205", optionID: "7a31c0e5b9d24f86a1e5c305", name: "Extras", kind: "multi_choice", def: "c0b1a2d3e4f5061728394a11", max: 7, single: 7, values: []value{
			{"c0b1a2d3e4f5061728394a09", "Extra cheese", 23000}, {"c0b1a2d3e4f5061728394a10", "Extra bacon", 39000}, {"c0b1a2d3e4f5061728394a11", "Extra patty", 125000}}},
		{id: "1d90f4a2c7e34b58a0c6d206", optionID: "7a31c0e5b9d24f86a1e5c306", name: "Leave out", kind: "multi_choice", def: "c0b1a2d3e4f5061728394a12", max: 3, single: 1, values: []value{
			{"c0b1a2d3e4f5061728394a12", "No onion", 0}, {"c0b1a2d3e4f5061728394a13", "No pickle", 0}, {"c0b1a2d3e4f5061728394a14", "No tomato", 0}}},
	}
}

func bundleGroups() []group {
	return []group{
		{id: "2e81a5b3d6f04c97b1d7e401", optionID: "8b42d1f6c0a35e97b2f6d401", name: "Choose a bowl", kind: "choice", def: "d1c2b3a4f5e6071829304b01", min: 1, max: 1, single: 1, values: []value{
			{"d1c2b3a4f5e6071829304b01", "Teriyaki bowl", 0}, {"d1c2b3a4f5e6071829304b02", "Curry bowl", 0}}},
		{id: "2e81a5b3d6f04c97b1d7e402", optionID: "8b42d1f6c0a35e97b2f6d402", name: "Mild or spicy?", kind: "choice", def: "d1c2b3a4f5e6071829304b03", min: 1, max: 1, single: 1,
			onlyWith: []string{"d1c2b3a4f5e6071829304b02"}, values: []value{
				{"d1c2b3a4f5e6071829304b03", "Mild", 0}, {"d1c2b3a4f5e6071829304b04", "Spicy", 0}}},
		{id: "2e81a5b3d6f04c97b1d7e403", optionID: "8b42d1f6c0a35e97b2f6d403", name: "Choose your sauces", kind: "multi_choice", def: "d1c2b3a4f5e6071829304b05", min: 1, max: 2, single: 1, free: 1, values: []value{
			{"d1c2b3a4f5e6071829304b05", "Garlic sauce", 10000}, {"d1c2b3a4f5e6071829304b06", "Chilli sauce", 10000}, {"d1c2b3a4f5e6071829304b07", "No sauce", 0}}},
		{id: "2e81a5b3d6f04c97b1d7e404", optionID: "8b42d1f6c0a35e97b2f6d404", name: "Add dips", kind: "multi_choice", def: "d1c2b3a4f5e6071829304b08", max: 2, single: 1, free: 1, values: []value{
			{"d1c2b3a4f5e6071829304b08", "Small dip", 10000}, {"d1c2b3a4f5e6071829304b09", "Large dip", 15000}}},
	}
}

// bindingJSON is how an item names one of its groups.
func (g group) bindingJSON() map[string]any {
	return map[string]any{"id": g.id, "option_id": g.optionID, "name": g.name,
		"prerequisite_values": append([]string{}, g.onlyWith...),
		"multi_choice_config": map[string]any{"total_range": map[string]any{"min": g.min, "max": g.max},
			"max_single_selections": g.single, "free_selections": g.free}}
}

// optionJSON is the group's values, which an answer holds beside its items.
func (g group) optionJSON() map[string]any {
	values := []any{}
	for _, v := range g.values {
		values = append(values, map[string]any{"id": v.id, "name": v.name, "price": v.price, "deposit": nil, "dietary_preferences": []any{},
			"multi_choice_config": map[string]any{"total_range": map[string]any{"min": 0, "max": 1}}})
	}
	return map[string]any{"id": g.optionID, "name": g.name, "type": g.kind, "default_value": g.def, "has_extra_info": false, "values": values}
}

func storeBySlug(slug string) *store {
	for i := range stores {
		if stores[i].slug == slug {
			return &stores[i]
		}
	}
	return nil
}

func storeByID(id string) *store {
	for i := range stores {
		if stores[i].id == id {
			return &stores[i]
		}
	}
	return nil
}

func (s *store) item(id string) *item {
	for i := range s.items {
		if s.items[i].id == id {
			return &s.items[i]
		}
	}
	return nil
}

// matches reports whether every word of q is in the name, ignoring case.
func matches(name, q string) bool {
	name = strings.ToLower(name)
	for _, w := range strings.Fields(strings.ToLower(q)) {
		if !strings.Contains(name, w) {
			return false
		}
	}
	return true
}

func euro(cents int64) string { return fmt.Sprintf("€%d.%02d", cents/100, cents%100) }

func amount(cents int64) map[string]any {
	return map[string]any{"amount": cents, "formatted_amount": euro(cents), "reason": nil}
}

func (s *store) venueJSON() map[string]any {
	return map[string]any{
		"id": s.id, "slug": s.slug, "name": s.name, "address": "Esimerkkikatu 5", "city": "Helsinki",
		"country": "FIN", "currency": "EUR", "delivers": true, "online": true, "product_line": "grocery",
		"estimate": 35, "estimate_range": "30-40", "location": []float64{24.9384, 60.1699},
		"short_description": "Everyday groceries and fresh produce", "price_range": 2,
		"rating": map[string]any{"rating": 4, "score": 8.9, "volume": 0},
		"badges": []any{}, "promotions": []any{}, "tags": []any{},
	}
}

func (i *item) inputType() string {
	if i.byPiece {
		return "number_of_items"
	}
	return "grams"
}

// pieces is the count that a weight of the item carries.
func (i *item) pieces(grams int) int {
	if i.byPiece {
		return grams / i.gramsStep
	}
	return 1
}

func (i *item) json() map[string]any {
	restrictions := []any{}
	if i.ageLimit > 0 {
		restrictions = append(restrictions,
			map[string]any{"type": "delivery_handshake", "age_limit": nil},
			map[string]any{"type": "alcohol", "age_limit": i.ageLimit})
	}
	var disabled any
	if i.stock == 0 {
		disabled = map[string]any{"disabled_reason": "out_of_stock", "text": "Out of stock"}
	}
	var original, unitInfo, weight, maxQty any
	var unitPrice any
	if i.original > 0 {
		original = i.original
	}
	if i.unitInfo != "" {
		unitInfo = i.unitInfo
	}
	if i.maxQty > 0 {
		maxQty = i.maxQty
	}
	if i.perKg > 0 {
		weight = map[string]any{"grams_per_step": i.gramsStep, "input_type": i.inputType(), "price_per_kg": i.perKg, "net_price_per_kg": nil}
		unitPrice = map[string]any{"base": 1, "unit": "kilogram", "price": i.perKg, "original_price": original, "net_price": nil, "original_net_price": nil}
	}
	bindings := []any{}
	for _, g := range i.groups {
		bindings = append(bindings, g.bindingJSON())
	}
	return map[string]any{
		"id": i.id, "name": i.name, "description": i.description, "price": i.price, "original_price": original,
		"alcohol_permille": i.permille, "restrictions": restrictions, "disabled_info": disabled,
		"options": bindings, "purchasable_balance": i.stock, "max_quantity_per_purchase": maxQty,
		"min_quantity_per_purchase": nil, "unit_info": unitInfo, "sell_by_weight_config": weight, "unit_price": unitPrice,
		"images":            []any{map[string]any{"url": "https://images.example/items/" + i.id + ".jpeg", "blurhash": "LEHV6nWB2yk8pyo0adR*.7kCMdnj"}},
		"vat_category_code": "standard", "checksum": "ck-" + i.id, "vat_percentage": 14, "vat_percentage_decimal": "14.0", "is_wolt_plus_only": false,
		"product_hierarchy_tags": []string{"PERISHABLE"}, "dietary_preferences": []any{},
		"has_extra_info": false, "net_price": nil, "variant": nil, "tags": []any{},
	}
}

// catalogue is the answer for a set of items: the items and the categories that hold them.
func catalogue(items []*item) map[string]any {
	var cats []any
	byCat := map[string][]string{}
	var order []string
	out, options := []any{}, []any{}
	for _, it := range items {
		out = append(out, it.json())
		for _, g := range it.groups {
			options = append(options, g.optionJSON())
		}
		if _, ok := byCat[it.categoryID]; !ok {
			order = append(order, it.categoryID)
		}
		byCat[it.categoryID] = append(byCat[it.categoryID], it.id)
	}
	for _, c := range order {
		cats = append(cats, map[string]any{"id": c, "item_ids": byCat[c]})
	}
	if cats == nil {
		cats = []any{}
	}
	return map[string]any{"selected_language": "en", "items": out, "categories": cats, "options": options, "variant_groups": []any{}}
}
