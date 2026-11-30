package example.shop;

public record Product(long id, String sku, String name, long priceCents, int stock) {
}
