package example.shop;

import java.time.OffsetDateTime;

public record OrderSummary(long id, String customerEmail, OffsetDateTime createdAt, long totalCents) {
}
