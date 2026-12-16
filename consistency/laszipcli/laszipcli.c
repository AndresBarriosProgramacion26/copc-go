// laszipcli recompresses a LAS or LAZ file with the LASzip C API, the one
// control the laszip Python package lacks: the chunk size.
//
//	laszipcli version
//	laszipcli compress <input> <output.laz> <chunk size>
//
// It links the system LASzip, so the bytes come from the version the LAZ
// specification names (3.4.3 and 3.4.4):
//
//	cc -o laszipcli laszipcli.c $(pkg-config --cflags --libs laszip)
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

#include <laszip/laszip_api.h>

static void fail(laszip_POINTER p, const char* what) {
	laszip_CHAR* msg = NULL;
	if (p) {
		laszip_get_error(p, &msg);
	}
	fprintf(stderr, "laszipcli: %s: %s\n", what, msg ? msg : "unknown error");
	exit(1);
}

int main(int argc, char** argv) {
	if (argc >= 2 && strcmp(argv[1], "version") == 0) {
		laszip_U8 major, minor;
		laszip_U16 revision;
		laszip_U32 build;
		laszip_get_version(&major, &minor, &revision, &build);
		printf("%d.%d.%d (%u)\n", major, minor, revision, build);
		return 0;
	}
	if (argc != 5 || strcmp(argv[1], "compress") != 0) {
		fprintf(stderr, "usage: laszipcli version | laszipcli compress <input> <output.laz> <chunk size>\n");
		return 2;
	}
	laszip_POINTER rd = NULL, wr = NULL;
	laszip_BOOL compressed = 0;
	if (laszip_create(&rd)) fail(NULL, "create reader");
	if (laszip_request_native_extension(rd, 1)) fail(rd, "reader native extension");
	if (laszip_open_reader(rd, argv[2], &compressed)) fail(rd, "open reader");

	laszip_header_struct* header = NULL;
	if (laszip_get_header_pointer(rd, &header)) fail(rd, "header");
	laszip_point_struct* in = NULL;
	if (laszip_get_point_pointer(rd, &in)) fail(rd, "reader point");
	laszip_I64 count = header->number_of_point_records
		? (laszip_I64)header->number_of_point_records
		: (laszip_I64)header->extended_number_of_point_records;

	if (laszip_create(&wr)) fail(NULL, "create writer");
	if (laszip_preserve_generating_software(wr, 1)) fail(wr, "preserve software");
	if (laszip_request_native_extension(wr, 1)) fail(wr, "writer native extension");
	if (laszip_set_header(wr, header)) fail(wr, "set header");
	if (laszip_set_chunk_size(wr, (laszip_U32)strtoul(argv[4], NULL, 10))) fail(wr, "set chunk size");
	if (laszip_open_writer(wr, argv[3], 1)) fail(wr, "open writer");

	for (laszip_I64 i = 0; i < count; i++) {
		if (laszip_read_point(rd)) fail(rd, "read point");
		if (laszip_set_point(wr, in)) fail(wr, "set point");
		if (laszip_write_point(wr)) fail(wr, "write point");
		if (laszip_update_inventory(wr)) fail(wr, "update inventory");
	}
	if (laszip_close_writer(wr)) fail(wr, "close writer");
	if (laszip_destroy(wr)) fail(wr, "destroy writer");
	if (laszip_close_reader(rd)) fail(rd, "close reader");
	if (laszip_destroy(rd)) fail(rd, "destroy reader");
	return 0;
}
