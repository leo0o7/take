// trashItem moves a file or folder to the Trash. On success it returns 0 and
// sets *result to where the item now is; otherwise it returns -1 and sets
// *message. The caller frees whichever was set.
int trashItem(const char *path, char **result, char **message);
