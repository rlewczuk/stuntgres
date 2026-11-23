/* Typed loader-only companion; every generic fakepq body remains resolution-only. */
#ifdef SPQlibVersion
#error "Compile this companion without the generic fixture symbol rename"
#endif
__attribute__((visibility("default")))
int SPQlibVersion(void)
{
    return 0;
}
