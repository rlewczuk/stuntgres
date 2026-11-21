package org.stuntgres.util;

import java.sql.Time;
import java.util.Calendar;

/**
 * A java.sql.Time that carries the calendar whose time zone the value belongs to. A
 * parameter of this class is sent with a time zone when it has a calendar and without one
 * when it has none.
 */
public class PGTime extends Time {
    private static final long serialVersionUID = 1L;

    private Calendar calendar;

    /**
     * Creates a value without a calendar.
     *
     * @param time milliseconds since 1970-01-01 00:00:00 GMT
     */
    public PGTime(long time) {
        this(time, null);
    }

    /**
     * Creates a value with a calendar.
     *
     * @param time milliseconds since 1970-01-01 00:00:00 GMT
     * @param calendar the calendar, or null
     */
    public PGTime(long time, Calendar calendar) {
        super(time);
        this.calendar = calendar;
    }

    /**
     * Sets the calendar.
     *
     * @param calendar the calendar, or null
     */
    public void setCalendar(Calendar calendar) {
        this.calendar = calendar;
    }

    /**
     * Returns the calendar.
     *
     * @return the calendar, or null
     */
    public Calendar getCalendar() {
        return calendar;
    }

    /** Combines the superclass hash with the calendar hash, using zero for no calendar. */
    @Override
    public int hashCode() {
        return 31 * super.hashCode() + (calendar == null ? 0 : calendar.hashCode());
    }

    /** Requires the exact same class, equal superclass values and equal calendars. */
    @Override
    public boolean equals(Object o) {
        if (this == o) {
            return true;
        }
        if (o == null || getClass() != o.getClass() || !super.equals(o)) {
            return false;
        }
        Calendar other = ((PGTime) o).calendar;
        return calendar == null ? other == null : calendar.equals(other);
    }

    /** The copy has a copy of the calendar. */
    @Override
    public Object clone() {
        PGTime copy = (PGTime) super.clone();
        if (calendar != null) {
            copy.calendar = (Calendar) calendar.clone();
        }
        return copy;
    }
}
