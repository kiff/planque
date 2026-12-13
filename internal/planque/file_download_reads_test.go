package planque

import "testing"

// A tool that answers with a file answers with a link: the connection service
// stages every file a tool returns in temporary storage and shares it through
// a presigned URL, valid an hour by default, that opens with no sign-in (its
// data-retention page). So a file download hands out a link, as Slack's
// downloads do, and goes only where KIFF asks.

func TestABexioFileDownloadGoesOnlyWhereKIFFAsks(t *testing.T) {
	heldOnlyWhereKIFFAsks(t, "bexio", "BEXIO_DOWNLOAD_FILE", "BEXIO_PREVIEW_FILE")
}

func TestABitbucketFileDownloadGoesOnlyWhereKIFFAsks(t *testing.T) {
	heldOnlyWhereKIFFAsks(t, "bitbucket", "BITBUCKET_DOWNLOAD_REPOSITORY_ARCHIVE")
}

func TestAConfluenceFileDownloadGoesOnlyWhereKIFFAsks(t *testing.T) {
	heldOnlyWhereKIFFAsks(t, "confluence", "CONFLUENCE_DOWNLOAD_ATTACHMENT")
}

func TestADropboxFileDownloadGoesOnlyWhereKIFFAsks(t *testing.T) {
	heldOnlyWhereKIFFAsks(t, "dropbox", "DROPBOX_DOWNLOAD_ZIP")
}

func TestAExcelFileDownloadGoesOnlyWhereKIFFAsks(t *testing.T) {
	heldOnlyWhereKIFFAsks(t, "excel", "EXCEL_DOWNLOAD_WORKBOOK")
}

func TestAFigmaFileDownloadGoesOnlyWhereKIFFAsks(t *testing.T) {
	heldOnlyWhereKIFFAsks(t, "figma", "FIGMA_DOWNLOAD_FIGMA_IMAGES")
}

func TestAGitHubFileDownloadGoesOnlyWhereKIFFAsks(t *testing.T) {
	heldOnlyWhereKIFFAsks(t, "github", "GITHUB_DOWNLOAD_AN_ARTIFACT", "GITHUB_DOWNLOAD_A_REPOSITORY_ARCHIVE_TAR", "GITHUB_DOWNLOAD_A_REPOSITORY_ARCHIVE_ZIP", "GITHUB_DOWNLOAD_JOB_LOGS_FOR_A_WORKFLOW_RUN", "GITHUB_DOWNLOAD_WORKFLOW_RUN_ATTEMPT_LOGS", "GITHUB_DOWNLOAD_WORKFLOW_RUN_LOGS")
}

func TestAGoogleDriveFileDownloadGoesOnlyWhereKIFFAsks(t *testing.T) {
	heldOnlyWhereKIFFAsks(t, "googledrive", "GOOGLEDRIVE_DOWNLOAD_FILE", "GOOGLEDRIVE_DOWNLOAD_FILE_OPERATION", "GOOGLEDRIVE_DOWNLOAD_FILE_REVISION")
}

func TestAGoogleSuperFileDownloadGoesOnlyWhereKIFFAsks(t *testing.T) {
	heldOnlyWhereKIFFAsks(t, "googlesuper", "GOOGLESUPER_DOWNLOAD_FILE", "GOOGLESUPER_DOWNLOAD_FILE_OPERATION", "GOOGLESUPER_DOWNLOAD_FILE_REVISION")
}

func TestAHubSpotFileDownloadGoesOnlyWhereKIFFAsks(t *testing.T) {
	heldOnlyWhereKIFFAsks(t, "hubspot", "HUBSPOT_DOWNLOAD_CMS_SOURCE_FILE")
}

func TestALexofficeFileDownloadGoesOnlyWhereKIFFAsks(t *testing.T) {
	heldOnlyWhereKIFFAsks(t, "lexoffice", "LEXOFFICE_DOWNLOAD_FILE")
}

func TestAMoneybirdFileDownloadGoesOnlyWhereKIFFAsks(t *testing.T) {
	heldOnlyWhereKIFFAsks(t, "moneybird", "MONEYBIRD_DOWNLOAD_DOCUMENT_ATTACHMENT")
}

func TestAOneDriveFileDownloadGoesOnlyWhereKIFFAsks(t *testing.T) {
	heldOnlyWhereKIFFAsks(t, "one_drive", "ONE_DRIVE_DOWNLOAD_FILE", "ONE_DRIVE_DOWNLOAD_FILE_BY_PATH", "ONE_DRIVE_DOWNLOAD_ITEM_AS_FORMAT", "ONE_DRIVE_DOWNLOAD_ITEM_THUMBNAIL", "ONE_DRIVE_DOWNLOAD_ITEM_VERSION", "ONE_DRIVE_DOWNLOAD_THUMBNAIL_BY_PATH")
}

func TestAPipedriveFileDownloadGoesOnlyWhereKIFFAsks(t *testing.T) {
	heldOnlyWhereKIFFAsks(t, "pipedrive", "PIPEDRIVE_DOWNLOAD_FILE")
}

func TestASalesforceFileDownloadGoesOnlyWhereKIFFAsks(t *testing.T) {
	heldOnlyWhereKIFFAsks(t, "salesforce", "SALESFORCE_DOWNLOAD_ATTACHMENT_BODY")
}

func TestASevDeskFileDownloadGoesOnlyWhereKIFFAsks(t *testing.T) {
	heldOnlyWhereKIFFAsks(t, "sevdesk", "SEVDESK_DOWNLOAD_DOCUMENT")
}

func TestASupabaseFileDownloadGoesOnlyWhereKIFFAsks(t *testing.T) {
	heldOnlyWhereKIFFAsks(t, "supabase", "SUPABASE_DOWNLOAD_PRIVATE_OBJECT", "SUPABASE_DOWNLOAD_PUBLIC_OBJECT", "SUPABASE_DOWNLOAD_SIGNED_OBJECT", "SUPABASE_DOWNLOAD_STORAGE_OBJECT", "SUPABASE_RENDER_AUTHENTICATED_IMAGE", "SUPABASE_RENDER_SIGNED_IMAGE")
}

func TestAWhatsAppFileDownloadGoesOnlyWhereKIFFAsks(t *testing.T) {
	heldOnlyWhereKIFFAsks(t, "whatsapp", "WHATSAPP_DOWNLOAD_MEDIA")
}

func TestAYouTubeFileDownloadGoesOnlyWhereKIFFAsks(t *testing.T) {
	heldOnlyWhereKIFFAsks(t, "youtube", "YOUTUBE_LOAD_CAPTIONS")
}

func TestAZendeskFileDownloadGoesOnlyWhereKIFFAsks(t *testing.T) {
	heldOnlyWhereKIFFAsks(t, "zendesk", "ZENDESK_DOWNLOAD_ATTACHMENT")
}

func TestAZohoFileDownloadGoesOnlyWhereKIFFAsks(t *testing.T) {
	heldOnlyWhereKIFFAsks(t, "zoho", "ZOHO_DOWNLOAD_RECORD_ATTACHMENT", "ZOHO_DOWNLOAD_RECORD_EMAIL_ATTACHMENT", "ZOHO_DOWNLOAD_RECORD_PHOTO")
}
