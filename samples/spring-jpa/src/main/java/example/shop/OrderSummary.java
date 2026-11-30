package example.shop;

import java.time.Instant;

public record OrderSummary(Long id, String customerEmail, Instant createdAt, Long totalCents) {
}
