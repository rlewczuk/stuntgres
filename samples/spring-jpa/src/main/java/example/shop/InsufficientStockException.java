package example.shop;

public class InsufficientStockException extends RuntimeException {

    public InsufficientStockException(long productId) {
        super("Product " + productId + " does not exist or is out of stock");
    }
}
