package pgcatalog

import (
	"stuntgres/internal/engine/catalog"
	"stuntgres/internal/engine/ids"
)

// Explicit metadata owned by the aggregate signatures implemented by the family
// binders. This is not an admission rule for other lookup-only routine aliases.
// PostgreSQL REL_18_0 catalog construction facts:
// https://github.com/postgres/postgres/blob/REL_18_0/src/include/catalog/pg_aggregate.dat
// XML aggregate OID2901 also follows REL_18_6 pg_aggregate.dat:
// https://github.com/postgres/postgres/blob/REL_18_6/src/include/catalog/pg_aggregate.dat
var AggregateDefinitions = [...]catalog.AggregateDefinition{
	{2050, "n", 0, [8]ids.OID{515, 0, 515, 0, 0, 0, 0, 0}, false, false, "r", "r", 1073, 2277, 0, 0, 0, "", "", false, false},                         // max(anyarray)
	{2051, "n", 0, [8]ids.OID{516, 0, 516, 0, 0, 0, 0, 0}, false, false, "r", "r", 1072, 2277, 0, 0, 0, "", "", false, false},                         // min(anyarray)
	{2100, "n", 0, [8]ids.OID{2746, 3389, 2785, 2786, 2787, 2746, 3387, 3389}, false, false, "r", "r", 0, 2281, 48, 2281, 48, "", "", false, false},   // avg(int8)
	{2101, "n", 0, [8]ids.OID{1963, 1964, 3324, 0, 0, 1963, 3571, 1964}, false, false, "r", "r", 0, 1016, 0, 1016, 0, "{0,0}", "{0,0}", true, true},   // avg(int4)
	{2102, "n", 0, [8]ids.OID{1962, 1964, 3324, 0, 0, 1962, 3570, 1964}, false, false, "r", "r", 0, 1016, 0, 1016, 0, "{0,0}", "{0,0}", true, true},   // avg(int2)
	{2103, "n", 0, [8]ids.OID{2858, 1837, 3337, 2740, 2741, 2858, 3548, 1837}, false, false, "r", "r", 0, 2281, 128, 2281, 128, "", "", false, false}, // avg(numeric)
	{2104, "n", 0, [8]ids.OID{208, 1830, 276, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 1022, 0, 0, 0, "{0,0,0}", "", true, false},                   // avg(float4)
	{2105, "n", 0, [8]ids.OID{222, 1830, 276, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 1022, 0, 0, 0, "{0,0,0}", "", true, false},                   // avg(float8)
	{2106, "n", 0, [8]ids.OID{1843, 1844, 3325, 6324, 6325, 1843, 3549, 1844}, false, false, "r", "r", 0, 2281, 40, 2281, 40, "", "", false, false},   // avg(interval)
	{2107, "n", 0, [8]ids.OID{2746, 3388, 2785, 2786, 2787, 2746, 3387, 3388}, false, false, "r", "r", 0, 2281, 48, 2281, 48, "", "", false, false},   // sum(int8)
	{2108, "n", 0, [8]ids.OID{1841, 0, 463, 0, 0, 1963, 3571, 3572}, false, false, "r", "r", 0, 20, 0, 1016, 0, "", "{0,0}", false, true},             // sum(int4)
	{2109, "n", 0, [8]ids.OID{1840, 0, 463, 0, 0, 1962, 3570, 3572}, false, false, "r", "r", 0, 20, 0, 1016, 0, "", "{0,0}", false, true},             // sum(int2)
	{2110, "n", 0, [8]ids.OID{204, 0, 204, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 700, 0, 0, 0, "", "", false, false},                             // sum(float4)
	{2111, "n", 0, [8]ids.OID{218, 0, 218, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 701, 0, 0, 0, "", "", false, false},                             // sum(float8)
	{2112, "n", 0, [8]ids.OID{894, 0, 894, 0, 0, 894, 895, 0}, false, false, "r", "r", 0, 790, 0, 790, 0, "", "", false, false},                       // sum(money)
	{2113, "n", 0, [8]ids.OID{1843, 6326, 3325, 6324, 6325, 1843, 3549, 6326}, false, false, "r", "r", 0, 2281, 40, 2281, 40, "", "", false, false},   // sum(interval)
	{2114, "n", 0, [8]ids.OID{2858, 3178, 3337, 2740, 2741, 2858, 3548, 3178}, false, false, "r", "r", 0, 2281, 128, 2281, 128, "", "", false, false}, // sum(numeric)
	{2115, "n", 0, [8]ids.OID{1236, 0, 1236, 0, 0, 0, 0, 0}, false, false, "r", "r", 413, 20, 0, 0, 0, "", "", false, false},                          // max(int8)
	{2116, "n", 0, [8]ids.OID{768, 0, 768, 0, 0, 0, 0, 0}, false, false, "r", "r", 521, 23, 0, 0, 0, "", "", false, false},                            // max(int4)
	{2117, "n", 0, [8]ids.OID{770, 0, 770, 0, 0, 0, 0, 0}, false, false, "r", "r", 520, 21, 0, 0, 0, "", "", false, false},                            // max(int2)
	{2118, "n", 0, [8]ids.OID{1965, 0, 1965, 0, 0, 0, 0, 0}, false, false, "r", "r", 610, 26, 0, 0, 0, "", "", false, false},                          // max(oid)
	{2119, "n", 0, [8]ids.OID{209, 0, 209, 0, 0, 0, 0, 0}, false, false, "r", "r", 623, 700, 0, 0, 0, "", "", false, false},                           // max(float4)
	{2120, "n", 0, [8]ids.OID{223, 0, 223, 0, 0, 0, 0, 0}, false, false, "r", "r", 674, 701, 0, 0, 0, "", "", false, false},                           // max(float8)
	{2122, "n", 0, [8]ids.OID{1138, 0, 1138, 0, 0, 0, 0, 0}, false, false, "r", "r", 1097, 1082, 0, 0, 0, "", "", false, false},                       // max(date)
	{2123, "n", 0, [8]ids.OID{1377, 0, 1377, 0, 0, 0, 0, 0}, false, false, "r", "r", 1112, 1083, 0, 0, 0, "", "", false, false},                       // max(time)
	{2124, "n", 0, [8]ids.OID{1379, 0, 1379, 0, 0, 0, 0, 0}, false, false, "r", "r", 1554, 1266, 0, 0, 0, "", "", false, false},                       // max(timetz)
	{2126, "n", 0, [8]ids.OID{2036, 0, 2036, 0, 0, 0, 0, 0}, false, false, "r", "r", 2064, 1114, 0, 0, 0, "", "", false, false},                       // max(timestamp)
	{2127, "n", 0, [8]ids.OID{1196, 0, 1196, 0, 0, 0, 0, 0}, false, false, "r", "r", 1324, 1184, 0, 0, 0, "", "", false, false},                       // max(timestamptz)
	{2128, "n", 0, [8]ids.OID{1198, 0, 1198, 0, 0, 0, 0, 0}, false, false, "r", "r", 1334, 1186, 0, 0, 0, "", "", false, false},                       // max(interval)
	{2129, "n", 0, [8]ids.OID{458, 0, 458, 0, 0, 0, 0, 0}, false, false, "r", "r", 666, 25, 0, 0, 0, "", "", false, false},                            // max(text)
	{2130, "n", 0, [8]ids.OID{1767, 0, 1767, 0, 0, 0, 0, 0}, false, false, "r", "r", 1756, 1700, 0, 0, 0, "", "", false, false},                       // max(numeric)
	{2131, "n", 0, [8]ids.OID{1237, 0, 1237, 0, 0, 0, 0, 0}, false, false, "r", "r", 412, 20, 0, 0, 0, "", "", false, false},                          // min(int8)
	{2132, "n", 0, [8]ids.OID{769, 0, 769, 0, 0, 0, 0, 0}, false, false, "r", "r", 97, 23, 0, 0, 0, "", "", false, false},                             // min(int4)
	{2133, "n", 0, [8]ids.OID{771, 0, 771, 0, 0, 0, 0, 0}, false, false, "r", "r", 95, 21, 0, 0, 0, "", "", false, false},                             // min(int2)
	{2134, "n", 0, [8]ids.OID{1966, 0, 1966, 0, 0, 0, 0, 0}, false, false, "r", "r", 609, 26, 0, 0, 0, "", "", false, false},                          // min(oid)
	{2135, "n", 0, [8]ids.OID{211, 0, 211, 0, 0, 0, 0, 0}, false, false, "r", "r", 622, 700, 0, 0, 0, "", "", false, false},                           // min(float4)
	{2136, "n", 0, [8]ids.OID{224, 0, 224, 0, 0, 0, 0, 0}, false, false, "r", "r", 672, 701, 0, 0, 0, "", "", false, false},                           // min(float8)
	{2138, "n", 0, [8]ids.OID{1139, 0, 1139, 0, 0, 0, 0, 0}, false, false, "r", "r", 1095, 1082, 0, 0, 0, "", "", false, false},                       // min(date)
	{2139, "n", 0, [8]ids.OID{1378, 0, 1378, 0, 0, 0, 0, 0}, false, false, "r", "r", 1110, 1083, 0, 0, 0, "", "", false, false},                       // min(time)
	{2140, "n", 0, [8]ids.OID{1380, 0, 1380, 0, 0, 0, 0, 0}, false, false, "r", "r", 1552, 1266, 0, 0, 0, "", "", false, false},                       // min(timetz)
	{2142, "n", 0, [8]ids.OID{2035, 0, 2035, 0, 0, 0, 0, 0}, false, false, "r", "r", 2062, 1114, 0, 0, 0, "", "", false, false},                       // min(timestamp)
	{2143, "n", 0, [8]ids.OID{1195, 0, 1195, 0, 0, 0, 0, 0}, false, false, "r", "r", 1322, 1184, 0, 0, 0, "", "", false, false},                       // min(timestamptz)
	{2144, "n", 0, [8]ids.OID{1197, 0, 1197, 0, 0, 0, 0, 0}, false, false, "r", "r", 1332, 1186, 0, 0, 0, "", "", false, false},                       // min(interval)
	{2145, "n", 0, [8]ids.OID{459, 0, 459, 0, 0, 0, 0, 0}, false, false, "r", "r", 664, 25, 0, 0, 0, "", "", false, false},                            // min(text)
	{2146, "n", 0, [8]ids.OID{1766, 0, 1766, 0, 0, 0, 0, 0}, false, false, "r", "r", 1754, 1700, 0, 0, 0, "", "", false, false},                       // min(numeric)
	{2147, "n", 0, [8]ids.OID{2804, 0, 463, 0, 0, 2804, 3547, 0}, false, false, "r", "r", 0, 20, 0, 20, 0, "0", "0", true, true},                      // count(any)
	{2148, "n", 0, [8]ids.OID{1836, 1838, 3341, 3335, 3336, 1836, 3569, 1838}, false, false, "r", "r", 0, 2281, 128, 2281, 128, "", "", false, false}, // variance(int8)
	{2149, "n", 0, [8]ids.OID{1835, 3391, 3338, 3339, 3340, 1835, 3568, 3391}, false, false, "r", "r", 0, 2281, 48, 2281, 48, "", "", false, false},   // variance(int4)
	{2150, "n", 0, [8]ids.OID{1834, 3391, 3338, 3339, 3340, 1834, 3567, 3391}, false, false, "r", "r", 0, 2281, 48, 2281, 48, "", "", false, false},   // variance(int2)
	{2151, "n", 0, [8]ids.OID{208, 1831, 276, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 1022, 0, 0, 0, "{0,0,0}", "", true, false},                   // variance(float4)
	{2152, "n", 0, [8]ids.OID{222, 1831, 276, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 1022, 0, 0, 0, "{0,0,0}", "", true, false},                   // variance(float8)
	{2153, "n", 0, [8]ids.OID{1833, 1838, 3341, 3335, 3336, 1833, 3548, 1838}, false, false, "r", "r", 0, 2281, 128, 2281, 128, "", "", false, false}, // variance(numeric)
	{2154, "n", 0, [8]ids.OID{1836, 1839, 3341, 3335, 3336, 1836, 3569, 1839}, false, false, "r", "r", 0, 2281, 128, 2281, 128, "", "", false, false}, // stddev(int8)
	{2155, "n", 0, [8]ids.OID{1835, 3393, 3338, 3339, 3340, 1835, 3568, 3393}, false, false, "r", "r", 0, 2281, 48, 2281, 48, "", "", false, false},   // stddev(int4)
	{2156, "n", 0, [8]ids.OID{1834, 3393, 3338, 3339, 3340, 1834, 3567, 3393}, false, false, "r", "r", 0, 2281, 48, 2281, 48, "", "", false, false},   // stddev(int2)
	{2157, "n", 0, [8]ids.OID{208, 1832, 276, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 1022, 0, 0, 0, "{0,0,0}", "", true, false},                   // stddev(float4)
	{2158, "n", 0, [8]ids.OID{222, 1832, 276, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 1022, 0, 0, 0, "{0,0,0}", "", true, false},                   // stddev(float8)
	{2159, "n", 0, [8]ids.OID{1833, 1839, 3341, 3335, 3336, 1833, 3548, 1839}, false, false, "r", "r", 0, 2281, 128, 2281, 128, "", "", false, false}, // stddev(numeric)
	{2236, "n", 0, [8]ids.OID{1892, 0, 1892, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 21, 0, 0, 0, "", "", false, false},                            // bit_and(int2)
	{2237, "n", 0, [8]ids.OID{1893, 0, 1893, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 21, 0, 0, 0, "", "", false, false},                            // bit_or(int2)
	{2238, "n", 0, [8]ids.OID{1898, 0, 1898, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 23, 0, 0, 0, "", "", false, false},                            // bit_and(int4)
	{2239, "n", 0, [8]ids.OID{1899, 0, 1899, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 23, 0, 0, 0, "", "", false, false},                            // bit_or(int4)
	{2240, "n", 0, [8]ids.OID{1904, 0, 1904, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 20, 0, 0, 0, "", "", false, false},                            // bit_and(int8)
	{2241, "n", 0, [8]ids.OID{1905, 0, 1905, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 20, 0, 0, 0, "", "", false, false},                            // bit_or(int8)
	{2242, "n", 0, [8]ids.OID{1673, 0, 1673, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 1560, 0, 0, 0, "", "", false, false},                          // bit_and(bit)
	{2243, "n", 0, [8]ids.OID{1674, 0, 1674, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 1560, 0, 0, 0, "", "", false, false},                          // bit_or(bit)
	{2244, "n", 0, [8]ids.OID{1063, 0, 1063, 0, 0, 0, 0, 0}, false, false, "r", "r", 1060, 1042, 0, 0, 0, "", "", false, false},                       // max(bpchar)
	{2245, "n", 0, [8]ids.OID{1064, 0, 1064, 0, 0, 0, 0, 0}, false, false, "r", "r", 1058, 1042, 0, 0, 0, "", "", false, false},                       // min(bpchar)
	{2335, "n", 0, [8]ids.OID{2333, 2334, 6293, 6294, 6295, 0, 0, 0}, true, false, "r", "r", 0, 2281, 0, 0, 0, "", "", false, false},                  // array_agg(anynonarray)
	{2517, "n", 0, [8]ids.OID{2515, 0, 2515, 0, 0, 3496, 3497, 3498}, false, false, "r", "r", 58, 16, 0, 2281, 16, "", "", false, false},              // bool_and
	{2518, "n", 0, [8]ids.OID{2516, 0, 2516, 0, 0, 3496, 3497, 3499}, false, false, "r", "r", 59, 16, 0, 2281, 16, "", "", false, false},              // bool_or
	{2519, "n", 0, [8]ids.OID{2515, 0, 2515, 0, 0, 3496, 3497, 3498}, false, false, "r", "r", 58, 16, 0, 2281, 16, "", "", false, false},              // every
	{2641, "n", 0, [8]ids.OID{1836, 1838, 3341, 3335, 3336, 1836, 3569, 1838}, false, false, "r", "r", 0, 2281, 128, 2281, 128, "", "", false, false}, // var_samp(int8)
	{2642, "n", 0, [8]ids.OID{1835, 3391, 3338, 3339, 3340, 1835, 3568, 3391}, false, false, "r", "r", 0, 2281, 48, 2281, 48, "", "", false, false},   // var_samp(int4)
	{2643, "n", 0, [8]ids.OID{1834, 3391, 3338, 3339, 3340, 1834, 3567, 3391}, false, false, "r", "r", 0, 2281, 48, 2281, 48, "", "", false, false},   // var_samp(int2)
	{2644, "n", 0, [8]ids.OID{208, 1831, 276, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 1022, 0, 0, 0, "{0,0,0}", "", true, false},                   // var_samp(float4)
	{2645, "n", 0, [8]ids.OID{222, 1831, 276, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 1022, 0, 0, 0, "{0,0,0}", "", true, false},                   // var_samp(float8)
	{2646, "n", 0, [8]ids.OID{1833, 1838, 3341, 3335, 3336, 1833, 3548, 1838}, false, false, "r", "r", 0, 2281, 128, 2281, 128, "", "", false, false}, // var_samp(numeric)
	{2712, "n", 0, [8]ids.OID{1836, 1839, 3341, 3335, 3336, 1836, 3569, 1839}, false, false, "r", "r", 0, 2281, 128, 2281, 128, "", "", false, false}, // stddev_samp(int8)
	{2713, "n", 0, [8]ids.OID{1835, 3393, 3338, 3339, 3340, 1835, 3568, 3393}, false, false, "r", "r", 0, 2281, 48, 2281, 48, "", "", false, false},   // stddev_samp(int4)
	{2714, "n", 0, [8]ids.OID{1834, 3393, 3338, 3339, 3340, 1834, 3567, 3393}, false, false, "r", "r", 0, 2281, 48, 2281, 48, "", "", false, false},   // stddev_samp(int2)
	{2715, "n", 0, [8]ids.OID{208, 1832, 276, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 1022, 0, 0, 0, "{0,0,0}", "", true, false},                   // stddev_samp(float4)
	{2716, "n", 0, [8]ids.OID{222, 1832, 276, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 1022, 0, 0, 0, "{0,0,0}", "", true, false},                   // stddev_samp(float8)
	{2717, "n", 0, [8]ids.OID{1833, 1839, 3341, 3335, 3336, 1833, 3548, 1839}, false, false, "r", "r", 0, 2281, 128, 2281, 128, "", "", false, false}, // stddev_samp(numeric)
	{2718, "n", 0, [8]ids.OID{1836, 2514, 3341, 3335, 3336, 1836, 3569, 2514}, false, false, "r", "r", 0, 2281, 128, 2281, 128, "", "", false, false}, // var_pop(int8)
	{2719, "n", 0, [8]ids.OID{1835, 3390, 3338, 3339, 3340, 1835, 3568, 3390}, false, false, "r", "r", 0, 2281, 48, 2281, 48, "", "", false, false},   // var_pop(int4)
	{2720, "n", 0, [8]ids.OID{1834, 3390, 3338, 3339, 3340, 1834, 3567, 3390}, false, false, "r", "r", 0, 2281, 48, 2281, 48, "", "", false, false},   // var_pop(int2)
	{2721, "n", 0, [8]ids.OID{208, 2512, 276, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 1022, 0, 0, 0, "{0,0,0}", "", true, false},                   // var_pop(float4)
	{2722, "n", 0, [8]ids.OID{222, 2512, 276, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 1022, 0, 0, 0, "{0,0,0}", "", true, false},                   // var_pop(float8)
	{2723, "n", 0, [8]ids.OID{1833, 2514, 3341, 3335, 3336, 1833, 3548, 2514}, false, false, "r", "r", 0, 2281, 128, 2281, 128, "", "", false, false}, // var_pop(numeric)
	{2724, "n", 0, [8]ids.OID{1836, 2596, 3341, 3335, 3336, 1836, 3569, 2596}, false, false, "r", "r", 0, 2281, 128, 2281, 128, "", "", false, false}, // stddev_pop(int8)
	{2725, "n", 0, [8]ids.OID{1835, 3392, 3338, 3339, 3340, 1835, 3568, 3392}, false, false, "r", "r", 0, 2281, 48, 2281, 48, "", "", false, false},   // stddev_pop(int4)
	{2726, "n", 0, [8]ids.OID{1834, 3392, 3338, 3339, 3340, 1834, 3567, 3392}, false, false, "r", "r", 0, 2281, 48, 2281, 48, "", "", false, false},   // stddev_pop(int2)
	{2727, "n", 0, [8]ids.OID{208, 2513, 276, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 1022, 0, 0, 0, "{0,0,0}", "", true, false},                   // stddev_pop(float4)
	{2728, "n", 0, [8]ids.OID{222, 2513, 276, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 1022, 0, 0, 0, "{0,0,0}", "", true, false},                   // stddev_pop(float8)
	{2729, "n", 0, [8]ids.OID{1833, 2596, 3341, 3335, 3336, 1833, 3548, 2596}, false, false, "r", "r", 0, 2281, 128, 2281, 128, "", "", false, false}, // stddev_pop(numeric)
	{2803, "n", 0, [8]ids.OID{1219, 0, 463, 0, 0, 1219, 3546, 0}, false, false, "r", "r", 0, 20, 0, 20, 0, "0", "0", true, true},                      // count()
	{2818, "n", 0, [8]ids.OID{2805, 0, 463, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 20, 0, 0, 0, "0", "", true, false},                             // regr_count
	{2819, "n", 0, [8]ids.OID{2806, 2807, 3342, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 1022, 0, 0, 0, "{0,0,0,0,0,0}", "", true, false},           // regr_sxx
	{2820, "n", 0, [8]ids.OID{2806, 2808, 3342, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 1022, 0, 0, 0, "{0,0,0,0,0,0}", "", true, false},           // regr_syy
	{2821, "n", 0, [8]ids.OID{2806, 2809, 3342, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 1022, 0, 0, 0, "{0,0,0,0,0,0}", "", true, false},           // regr_sxy
	{2822, "n", 0, [8]ids.OID{2806, 2810, 3342, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 1022, 0, 0, 0, "{0,0,0,0,0,0}", "", true, false},           // regr_avgx
	{2823, "n", 0, [8]ids.OID{2806, 2811, 3342, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 1022, 0, 0, 0, "{0,0,0,0,0,0}", "", true, false},           // regr_avgy
	{2824, "n", 0, [8]ids.OID{2806, 2812, 3342, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 1022, 0, 0, 0, "{0,0,0,0,0,0}", "", true, false},           // regr_r2
	{2825, "n", 0, [8]ids.OID{2806, 2813, 3342, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 1022, 0, 0, 0, "{0,0,0,0,0,0}", "", true, false},           // regr_slope
	{2826, "n", 0, [8]ids.OID{2806, 2814, 3342, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 1022, 0, 0, 0, "{0,0,0,0,0,0}", "", true, false},           // regr_intercept
	{2827, "n", 0, [8]ids.OID{2806, 2815, 3342, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 1022, 0, 0, 0, "{0,0,0,0,0,0}", "", true, false},           // covar_pop
	{2828, "n", 0, [8]ids.OID{2806, 2816, 3342, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 1022, 0, 0, 0, "{0,0,0,0,0,0}", "", true, false},           // covar_samp
	{2829, "n", 0, [8]ids.OID{2806, 2817, 3342, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 1022, 0, 0, 0, "{0,0,0,0,0,0}", "", true, false},           // corr
	{2901, "n", 0, [8]ids.OID{2900, 0, 0, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 142, 0, 0, 0, "", "", false, false},                              // xmlagg(xml)
	{3175, "n", 0, [8]ids.OID{3173, 3174, 0, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 2281, 0, 0, 0, "", "", false, false},                          // json_agg
	{3197, "n", 0, [8]ids.OID{3180, 3196, 0, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 2281, 0, 0, 0, "", "", false, false},                          // json_object_agg
	{3267, "n", 0, [8]ids.OID{3265, 3266, 0, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 2281, 0, 0, 0, "", "", false, false},                          // jsonb_agg
	{3270, "n", 0, [8]ids.OID{3268, 3269, 0, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 2281, 0, 0, 0, "", "", false, false},                          // jsonb_object_agg
	catalog.StringAggregateDefinition(3538), // string_agg(text,text)
	catalog.StringAggregateDefinition(3545), // string_agg(bytea,bytea)
	{3972, "o", 1, [8]ids.OID{3970, 3973, 0, 0, 0, 0, 0, 0}, true, false, "s", "s", 0, 2281, 0, 0, 0, "", "", false, false},          // percentile_disc(float8,anyelement)
	{3974, "o", 1, [8]ids.OID{3970, 3975, 0, 0, 0, 0, 0, 0}, false, false, "s", "s", 0, 2281, 0, 0, 0, "", "", false, false},         // percentile_cont(float8,float8)
	{3976, "o", 1, [8]ids.OID{3970, 3977, 0, 0, 0, 0, 0, 0}, false, false, "s", "s", 0, 2281, 0, 0, 0, "", "", false, false},         // percentile_cont(float8,interval)
	{3978, "o", 1, [8]ids.OID{3970, 3979, 0, 0, 0, 0, 0, 0}, true, false, "s", "s", 0, 2281, 0, 0, 0, "", "", false, false},          // percentile_disc(_float8,anyelement)
	{3980, "o", 1, [8]ids.OID{3970, 3981, 0, 0, 0, 0, 0, 0}, false, false, "s", "s", 0, 2281, 0, 0, 0, "", "", false, false},         // percentile_cont(_float8,float8)
	{3982, "o", 1, [8]ids.OID{3970, 3983, 0, 0, 0, 0, 0, 0}, false, false, "s", "s", 0, 2281, 0, 0, 0, "", "", false, false},         // percentile_cont(_float8,interval)
	{3984, "o", 0, [8]ids.OID{3970, 3985, 0, 0, 0, 0, 0, 0}, true, false, "s", "s", 0, 2281, 0, 0, 0, "", "", false, false},          // mode
	{3986, "h", 1, [8]ids.OID{3971, 3987, 0, 0, 0, 0, 0, 0}, true, false, "w", "w", 0, 2281, 0, 0, 0, "", "", false, false},          // rank(any)
	{3988, "h", 1, [8]ids.OID{3971, 3989, 0, 0, 0, 0, 0, 0}, true, false, "w", "w", 0, 2281, 0, 0, 0, "", "", false, false},          // percent_rank(any)
	{3990, "h", 1, [8]ids.OID{3971, 3991, 0, 0, 0, 0, 0, 0}, true, false, "w", "w", 0, 2281, 0, 0, 0, "", "", false, false},          // cume_dist(any)
	{3992, "h", 1, [8]ids.OID{3971, 3993, 0, 0, 0, 0, 0, 0}, true, false, "w", "w", 0, 2281, 0, 0, 0, "", "", false, false},          // dense_rank(any)
	{4053, "n", 0, [8]ids.OID{4051, 4052, 6296, 6297, 6298, 0, 0, 0}, true, false, "r", "r", 0, 2281, 0, 0, 0, "", "", false, false}, // array_agg(anyarray)
	{4301, "n", 0, [8]ids.OID{4299, 4300, 0, 0, 0, 0, 0, 0}, true, false, "r", "r", 0, 2281, 0, 0, 0, "", "", false, false},          // range_agg(anyrange)
	{4389, "n", 0, [8]ids.OID{4388, 0, 4388, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 4537, 0, 0, 0, "", "", false, false},         // range_intersect_agg(anymultirange)
	{4450, "n", 0, [8]ids.OID{4401, 0, 4401, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 3831, 0, 0, 0, "", "", false, false},         // range_intersect_agg(anyrange)
	{5099, "n", 0, [8]ids.OID{5097, 0, 5097, 0, 0, 0, 0, 0}, false, false, "r", "r", 5074, 5069, 0, 0, 0, "", "", false, false},      // max(xid8)
	{5100, "n", 0, [8]ids.OID{5098, 0, 5098, 0, 0, 0, 0, 0}, false, false, "r", "r", 5073, 5069, 0, 0, 0, "", "", false, false},      // min(xid8)
	{6164, "n", 0, [8]ids.OID{1894, 0, 1894, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 21, 0, 0, 0, "", "", false, false},           // bit_xor(int2)
	{6165, "n", 0, [8]ids.OID{1900, 0, 1900, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 23, 0, 0, 0, "", "", false, false},           // bit_xor(int4)
	{6166, "n", 0, [8]ids.OID{1906, 0, 1906, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 20, 0, 0, 0, "", "", false, false},           // bit_xor(int8)
	{6167, "n", 0, [8]ids.OID{1675, 0, 1675, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 1560, 0, 0, 0, "", "", false, false},         // bit_xor(bit)
	{6227, "n", 0, [8]ids.OID{6225, 6226, 0, 0, 0, 0, 0, 0}, true, false, "r", "r", 0, 2281, 0, 0, 0, "", "", false, false},          // range_agg(anymultirange)
	{6276, "n", 0, [8]ids.OID{6275, 3174, 0, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 2281, 0, 0, 0, "", "", false, false},         // json_agg_strict
	{6280, "n", 0, [8]ids.OID{6277, 3196, 0, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 2281, 0, 0, 0, "", "", false, false},         // json_object_agg_strict
	{6281, "n", 0, [8]ids.OID{6278, 3196, 0, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 2281, 0, 0, 0, "", "", false, false},         // json_object_agg_unique
	{6282, "n", 0, [8]ids.OID{6279, 3196, 0, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 2281, 0, 0, 0, "", "", false, false},         // json_object_agg_unique_strict
	{6284, "n", 0, [8]ids.OID{6283, 3266, 0, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 2281, 0, 0, 0, "", "", false, false},         // jsonb_agg_strict
	{6288, "n", 0, [8]ids.OID{6285, 3269, 0, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 2281, 0, 0, 0, "", "", false, false},         // jsonb_object_agg_strict
	{6289, "n", 0, [8]ids.OID{6286, 3269, 0, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 2281, 0, 0, 0, "", "", false, false},         // jsonb_object_agg_unique
	{6290, "n", 0, [8]ids.OID{6287, 3269, 0, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 2281, 0, 0, 0, "", "", false, false},         // jsonb_object_agg_unique_strict
	{6291, "n", 0, [8]ids.OID{6292, 0, 6292, 0, 0, 0, 0, 0}, false, false, "r", "r", 0, 2283, 0, 0, 0, "", "", false, false},         // any_value(anyelement)
	{6395, "n", 0, [8]ids.OID{6393, 0, 6393, 0, 0, 0, 0, 0}, false, false, "r", "r", 1959, 17, 0, 0, 0, "", "", false, false},        // max(bytea)
	{6396, "n", 0, [8]ids.OID{6394, 0, 6394, 0, 0, 0, 0, 0}, false, false, "r", "r", 1957, 17, 0, 0, 0, "", "", false, false},        // min(bytea)
}
