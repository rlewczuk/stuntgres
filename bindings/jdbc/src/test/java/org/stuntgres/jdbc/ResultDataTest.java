package org.stuntgres.jdbc;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

import java.util.ArrayList;
import java.util.List;
import org.junit.jupiter.api.Test;
import org.stuntgres.pq.PqFixtures;
import org.stuntgres.pq.PqResult;
import org.stuntgres.testing.UnitTest;

@UnitTest
class ResultDataTest {
    @Test
    void pqResult() {
        ResultData data = new PqResultData(PqFixtures.rows(new String[] {"id", "label"},
                new int[] {23, 1043}, new int[] {-1, 12},
                new String[][] {{"1", "é"}, {"2", null}, {"3", ""}}));
        assertEquals(3, data.rowCount());
        assertEquals(2, data.columnCount());
        assertColumn(data, 0, "id", 23, -1);
        assertColumn(data, 1, "label", 1043, 12);
        assertEquals("1", data.string(0, 0));
        assertEquals("2", data.string(1, 0));
        assertEquals("3", data.string(2, 0));
        assertLabelCells(data);
    }

    @Test
    void pqParts() {
        PqResult first = oneColumn("first", 25, -1, new String[][] {{"10"}, {"20"}});
        PqResult later = oneColumn("later", 1043, 8, new String[][] {{"30"}});
        List<PqResult> parts = new ArrayList<>(List.of(first, later));
        ResultData data = new PqResultData(parts);
        assertChunkRows(data);
        assertColumn(data, 0, "first", 25, -1);
        parts.clear();
        assertChunkRows(data);
        assertColumn(data, 0, "first", 25, -1);

        PqResult empty = oneColumn("emptyFirst", 1043, 12, new String[0][]);
        ResultData withEmptyChunks = new PqResultData(
                List.of(empty, empty, first, empty, empty, later, empty, empty));
        assertChunkRows(withEmptyChunks);
        assertColumn(withEmptyChunks, 0, "emptyFirst", 1043, 12);

        ResultData singleton = new PqResultData(List.of(later));
        assertEquals(1, singleton.rowCount());
        assertEquals(1, singleton.columnCount());
        assertEquals("later", singleton.name(0));
        assertEquals("30", singleton.string(0, 0));
    }

    @Test
    void pqNoParts() {
        ResultData none = new PqResultData(List.of());
        assertEquals(0, none.rowCount());
        assertEquals(0, none.columnCount());
        assertThrows(IndexOutOfBoundsException.class, () -> none.name(0));
        assertThrows(IndexOutOfBoundsException.class, () -> none.string(0, 0));

        ResultData allEmpty = new PqResultData(List.of(
                oneColumn("emptyFirst", 1043, 12, new String[0][]),
                oneColumn("emptyLater", 25, -1, new String[0][])));
        assertEquals(0, allEmpty.rowCount());
        assertEquals(1, allEmpty.columnCount());
        assertColumn(allEmpty, 0, "emptyFirst", 1043, 12);
        assertThrows(IndexOutOfBoundsException.class, () -> allEmpty.string(0, 0));
    }

    @Test
    void memory() {
        ResultData data = new MemoryResultData(new String[] {"id", "label"}, new int[] {23, 25},
                List.of(new String[] {"1", "é"}, new String[] {"2", null}, new String[] {"3", ""}));
        assertEquals(3, data.rowCount());
        assertEquals(2, data.columnCount());
        assertColumn(data, 0, "id", 23, -1);
        assertColumn(data, 1, "label", 25, -1);
        assertLabelCells(data);
    }

    @Test
    void memoryIsACopy() {
        String[] names = {"id", "label"};
        int[] oids = {23, 25};
        String[] first = {"7", "é"};
        String[] second = {"8", null};
        List<String[]> rows = new ArrayList<>(List.of(first, second));
        ResultData data = new MemoryResultData(names, oids, rows);

        names[0] = "changed";
        names[1] = "alsoChanged";
        oids[0] = 20;
        oids[1] = 1043;
        first[0] = "changed";
        first[1] = null;
        second[0] = "changed";
        second[1] = "changed";
        rows.set(0, new String[] {"replacement", "row"});
        rows.clear();

        assertEquals(2, data.rowCount());
        assertEquals(2, data.columnCount());
        assertEquals("id", data.name(0));
        assertEquals("label", data.name(1));
        assertEquals(23, data.typeOid(0));
        assertEquals(25, data.typeOid(1));
        assertEquals("7", data.string(0, 0));
        assertEquals("é", data.string(0, 1));
        assertEquals("8", data.string(1, 0));
        assertNull(data.string(1, 1));
    }

    @Test
    void outOfRange() {
        ResultData single = new PqResultData(
                oneColumn("id", 23, -1, new String[][] {{"1"}, {"2"}}));
        ResultData multipart = new PqResultData(List.of(
                oneColumn("id", 23, -1, new String[][] {{"1"}}),
                oneColumn("id", 23, -1, new String[][] {{"2"}})));
        ResultData memory = new MemoryResultData(new String[] {"id"}, new int[] {23},
                List.of(new String[] {"1"}, new String[] {"2"}));
        assertBounds(single);
        assertBounds(multipart);
        assertBounds(memory);
        assertInvalidCell(multipart, 1, -1);
        assertInvalidCell(multipart, 1, 1);
    }

    private static PqResult oneColumn(String name, int oid, int modifier, String[][] rows) {
        return PqFixtures.rows(new String[] {name}, new int[] {oid}, new int[] {modifier}, rows);
    }

    private static void assertColumn(ResultData data, int column, String name, int oid, int mod) {
        assertEquals(name, data.name(column));
        assertEquals(oid, data.typeOid(column));
        assertEquals(mod, data.typeModifier(column));
        assertEquals(0, data.tableOid(column));
        assertEquals(0, data.tableColumn(column));
    }

    private static void assertLabelCells(ResultData data) {
        assertFalse(data.isNull(0, 1));
        assertEquals("é", data.string(0, 1));
        byte[] bytes = data.bytes(0, 1);
        assertArrayEquals(new byte[] {-61, -87}, bytes);
        bytes[0] = 0;
        assertArrayEquals(new byte[] {-61, -87}, data.bytes(0, 1));

        assertTrue(data.isNull(1, 1));
        assertNull(data.string(1, 1));
        assertNull(data.bytes(1, 1));

        assertFalse(data.isNull(2, 1));
        assertEquals("", data.string(2, 1));
        byte[] empty = data.bytes(2, 1);
        assertNotNull(empty);
        assertEquals(0, empty.length);
    }

    private static void assertChunkRows(ResultData data) {
        assertEquals(3, data.rowCount());
        assertEquals(1, data.columnCount());
        assertEquals("10", data.string(0, 0));
        assertEquals("20", data.string(1, 0));
        assertEquals("30", data.string(2, 0));
        assertFalse(data.isNull(2, 0));
        assertArrayEquals(new byte[] {51, 48}, data.bytes(2, 0));
    }

    private static void assertBounds(ResultData data) {
        assertInvalidCell(data, -1, 0);
        assertInvalidCell(data, 2, 0);
        assertInvalidColumn(data, -1);
        assertInvalidColumn(data, 1);
    }

    private static void assertInvalidCell(ResultData data, int row, int column) {
        assertThrows(IndexOutOfBoundsException.class, () -> data.isNull(row, column));
        assertThrows(IndexOutOfBoundsException.class, () -> data.string(row, column));
        assertThrows(IndexOutOfBoundsException.class, () -> data.bytes(row, column));
    }

    private static void assertInvalidColumn(ResultData data, int column) {
        assertInvalidCell(data, 0, column);
        assertThrows(IndexOutOfBoundsException.class, () -> data.name(column));
        assertThrows(IndexOutOfBoundsException.class, () -> data.typeOid(column));
        assertThrows(IndexOutOfBoundsException.class, () -> data.typeModifier(column));
        assertThrows(IndexOutOfBoundsException.class, () -> data.tableOid(column));
        assertThrows(IndexOutOfBoundsException.class, () -> data.tableColumn(column));
    }
}
