package org.stuntgres.jdbc;

import static java.nio.charset.StandardCharsets.UTF_8;
import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.util.List;
import org.junit.jupiter.api.Test;
import org.stuntgres.testing.UnitTest;

/** Copying, mutating and bounds of the editable text row store. */
@UnitTest
class EditableResultDataTest {
    @Test
    void copiesRowsAndDescriptors() {
        MemoryResultData source = source();
        EditableResultData copy = new EditableResultData(source);
        assertEquals(2, copy.rowCount());
        assertEquals(2, copy.columnCount());
        assertEquals("id", copy.name(0));
        assertEquals("s", copy.name(1));
        assertEquals(23, copy.typeOid(0));
        assertEquals(25, copy.typeOid(1));
        assertEquals(-1, copy.typeModifier(0));
        assertEquals(0, copy.tableOid(0));
        assertEquals(0, copy.tableColumn(0));
        assertEquals(-1, copy.typeModifier(1));
        assertEquals(0, copy.tableOid(1));
        assertEquals(0, copy.tableColumn(1));
        assertEquals("1", copy.string(0, 0));
        assertEquals("é", copy.string(0, 1));
        assertTrue(copy.isNull(1, 1));
        assertNull(copy.string(1, 1));
        assertNull(copy.bytes(1, 1));
        assertArrayEquals("é".getBytes(UTF_8), copy.bytes(0, 1));
        MemoryResultData inner = source();
        ResultData described = new ResultData() {
            public int rowCount() { return inner.rowCount(); }
            public int columnCount() { return inner.columnCount(); }
            public String name(int column) { return inner.name(column); }
            public int typeOid(int column) { return inner.typeOid(column); }
            public int typeModifier(int column) { return 40 + column; }
            public int tableOid(int column) { return 700 + column; }
            public int tableColumn(int column) { return 3 + column; }
            public boolean isNull(int row, int column) { return inner.isNull(row, column); }
            public String string(int row, int column) { return inner.string(row, column); }
            public byte[] bytes(int row, int column) { return inner.bytes(row, column); }
        };
        EditableResultData describedCopy = new EditableResultData(described);
        assertEquals(700, describedCopy.tableOid(0));
        assertEquals(701, describedCopy.tableOid(1));
        assertEquals(3, describedCopy.tableColumn(0));
        assertEquals(4, describedCopy.tableColumn(1));
        assertEquals(40, describedCopy.typeModifier(0));
        assertEquals(41, describedCopy.typeModifier(1));
    }
    @Test
    void setRowReplacesCells() {
        EditableResultData copy = new EditableResultData(source());
        copy.setRow(1, new String[] {"9", "z"});
        assertEquals(2, copy.rowCount());
        assertEquals("9", copy.string(1, 0));
        assertEquals("z", copy.string(1, 1));
        assertEquals("1", copy.string(0, 0));
        assertEquals("é", copy.string(0, 1));
    }
    @Test
    void addRowAppends() {
        EditableResultData copy = new EditableResultData(source());
        copy.addRow(new String[] {"3", null});
        assertEquals(3, copy.rowCount());
        assertEquals("3", copy.string(2, 0));
        assertTrue(copy.isNull(2, 1));
        assertEquals("1", copy.string(0, 0));
        assertEquals("é", copy.string(0, 1));
        assertEquals("2", copy.string(1, 0));
        assertTrue(copy.isNull(1, 1));
    }
    @Test
    void removeRowRemoves() {
        EditableResultData copy = new EditableResultData(source());
        copy.addRow(new String[] {"3", null});
        copy.removeRow(1);
        assertEquals(2, copy.rowCount());
        assertEquals("1", copy.string(0, 0));
        assertEquals("3", copy.string(1, 0));
        assertTrue(copy.isNull(1, 1));
    }
    @Test
    void rejectsBadIndexes() {
        EditableResultData copy = new EditableResultData(source());
        String[] two = {"1", "2"};
        assertThrows(IndexOutOfBoundsException.class, () -> copy.setRow(2, two));
        assertThrows(IndexOutOfBoundsException.class, () -> copy.setRow(-1, two));
        assertThrows(IndexOutOfBoundsException.class, () -> copy.removeRow(2));
        assertThrows(IndexOutOfBoundsException.class, () -> copy.removeRow(-1));
        assertThrows(IndexOutOfBoundsException.class, () -> copy.name(2));
        assertThrows(IndexOutOfBoundsException.class, () -> copy.typeOid(-1));
        assertThrows(IndexOutOfBoundsException.class, () -> copy.typeModifier(2));
        assertThrows(IndexOutOfBoundsException.class, () -> copy.tableOid(-1));
        assertThrows(IndexOutOfBoundsException.class, () -> copy.tableColumn(2));
        assertThrows(IndexOutOfBoundsException.class, () -> copy.string(2, 0));
        assertThrows(IndexOutOfBoundsException.class, () -> copy.string(0, 2));
        assertThrows(IndexOutOfBoundsException.class, () -> copy.isNull(2, 0));
        assertThrows(IndexOutOfBoundsException.class, () -> copy.isNull(0, 2));
        assertThrows(IndexOutOfBoundsException.class, () -> copy.bytes(2, 0));
        assertThrows(IndexOutOfBoundsException.class, () -> copy.bytes(0, 2));
    }
    @Test
    void rejectsWrongValueLength() {
        EditableResultData copy = new EditableResultData(source());
        assertThrows(IllegalArgumentException.class, () -> copy.setRow(0, new String[] {"1"}));
        assertThrows(IllegalArgumentException.class,
                () -> copy.addRow(new String[] {"1", "2", "3"}));
        assertEquals(2, copy.rowCount());
        assertEquals("1", copy.string(0, 0));
        assertEquals("é", copy.string(0, 1));
        assertEquals("2", copy.string(1, 0));
        assertTrue(copy.isNull(1, 1));
    }
    private static MemoryResultData source() {
        return new MemoryResultData(
                new String[] {"id", "s"}, new int[] {23, 25},
                List.of(new String[] {"1", "é"}, new String[] {"2", null}));
    }
}