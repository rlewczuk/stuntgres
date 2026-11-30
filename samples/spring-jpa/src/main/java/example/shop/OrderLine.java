package example.shop;

import java.io.Serializable;

import jakarta.persistence.Embeddable;
import jakarta.persistence.EmbeddedId;
import jakarta.persistence.Entity;
import jakarta.persistence.FetchType;
import jakarta.persistence.ManyToOne;
import jakarta.persistence.MapsId;
import jakarta.persistence.Table;

@Entity
@Table(name = "order_lines")
public class OrderLine {

    @Embeddable
    public record Key(Long orderId, Long productId) implements Serializable {
    }

    @EmbeddedId
    private Key id;

    @MapsId("orderId")
    @ManyToOne(optional = false, fetch = FetchType.LAZY)
    private Order order;

    @MapsId("productId")
    @ManyToOne(optional = false, fetch = FetchType.LAZY)
    private Product product;

    private int quantity;

    private long priceCents;

    protected OrderLine() {
    }

    OrderLine(Order order, Product product, int quantity) {
        this.id = new Key(order.getId(), product.getId());
        this.order = order;
        this.product = product;
        this.quantity = quantity;
        this.priceCents = product.getPriceCents();
    }

    public Key getId() {
        return id;
    }

    public int getQuantity() {
        return quantity;
    }
}
