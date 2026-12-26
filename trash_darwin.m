#import <Foundation/Foundation.h>
#include <stdlib.h>
#include <string.h>
#include "trash_darwin.h"

int trashItem(const char *path, char **result, char **message) {
	@autoreleasepool {
		NSFileManager *files = [NSFileManager defaultManager];
		NSString *name = [files stringWithFileSystemRepresentation:path length:strlen(path)];
		NSURL *moved = nil;
		NSError *error = nil;
		if (![files trashItemAtURL:[NSURL fileURLWithPath:name] resultingItemURL:&moved error:&error]) {
			*message = strdup(error.localizedDescription.UTF8String);
			return -1;
		}
		*result = strdup(moved ? moved.fileSystemRepresentation : "");
		return 0;
	}
}
