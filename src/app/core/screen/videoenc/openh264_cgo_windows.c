#define WIN32_LEAN_AND_MEAN
#include <windows.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

// Minimal OpenH264 2.x ABI (loaded dynamically via LoadLibraryW — zero static linking).
typedef enum {
    DISC_OH264_CAMERA_VIDEO_REAL_TIME = 0,
    DISC_OH264_SCREEN_CONTENT_REAL_TIME = 1
} DiscOH264UsageType;

typedef enum {
    DISC_OH264_RC_QUALITY_MODE = 0,
    DISC_OH264_RC_BITRATE_MODE = 1,
    DISC_OH264_RC_BUFFERBASED_MODE = 2,
    DISC_OH264_RC_TIMESTAMP_MODE = 3,
    DISC_OH264_RC_BITRATE_MODE_POST_SKIP = 4,
    DISC_OH264_RC_OFF_MODE = -1
} DiscOH264RCMode;

typedef enum {
    DISC_OH264_CSP_I420 = 23
} DiscOH264ColorSpace;

typedef enum {
    DISC_OH264_FRAME_IDR = 1,
    DISC_OH264_FRAME_I   = 2,
    DISC_OH264_FRAME_P   = 3,
    DISC_OH264_FRAME_SKIP = 4
} DiscOH264FrameType;

typedef struct {
    int iUsageType;
    int iPicWidth;
    int iPicHeight;
    int iTargetBitrate;
    int iRCMode;
    float fMaxFrameRate;
} DiscSEncParamBase;

// OpenH264 2.4.1 SEncParamExt ABI (codec_app_def.h).
#define DISC_OH264_MAX_SPATIAL_LAYER_NUM 4
#define DISC_OH264_MAX_SLICES_NUM_TMP 35

typedef enum {
    DISC_OH264_SM_SINGLE_SLICE = 0,
    DISC_OH264_SM_FIXEDSLCNUM_SLICE = 1
} DiscOH264SliceMode;

typedef enum {
    DISC_OH264_PRO_BASELINE = 66,
    DISC_OH264_PRO_MAIN     = 77,
    DISC_OH264_PRO_HIGH     = 100
} DiscOH264ProfileIdc;

typedef enum {
    DISC_OH264_LOW_COMPLEXITY    = 0,
    DISC_OH264_MEDIUM_COMPLEXITY = 1,
    DISC_OH264_HIGH_COMPLEXITY   = 2
} DiscOH264ComplexityMode;

typedef struct {
    int          uiSliceMode;
    unsigned int uiSliceNum;
    unsigned int uiSliceMbNum[DISC_OH264_MAX_SLICES_NUM_TMP];
    unsigned int uiSliceSizeConstraint;
} DiscSSliceArgument;

typedef struct {
    int                iVideoWidth;
    int                iVideoHeight;
    float              fFrameRate;
    int                iSpatialBitrate;
    int                iMaxSpatialBitrate;
    int                uiProfileIdc;
    int                uiLevelIdc;
    int                iDLayerQp;
    DiscSSliceArgument sSliceArgument;
    unsigned char      bVideoSignalTypePresent;
    unsigned char      uiVideoFormat;
    unsigned char      bFullRange;
    unsigned char      bColorDescriptionPresent;
    unsigned char      uiColorPrimaries;
    unsigned char      uiTransferCharacteristics;
    unsigned char      uiColorMatrix;
    unsigned char      bAspectRatioPresent;
    int                eAspectRatio;
    unsigned short     sAspectRatioExtWidth;
    unsigned short     sAspectRatioExtHeight;
} DiscSSpatialLayerConfig;

typedef struct {
    int                     iUsageType;
    int                     iPicWidth;
    int                     iPicHeight;
    int                     iTargetBitrate;
    int                     iRCMode;
    float                   fMaxFrameRate;

    int                     iTemporalLayerNum;
    int                     iSpatialLayerNum;
    DiscSSpatialLayerConfig sSpatialLayers[DISC_OH264_MAX_SPATIAL_LAYER_NUM];

    int                     iComplexityMode;
    unsigned int            uiIntraPeriod;
    int                     iNumRefFrame;
    int                     eSpsPpsIdStrategy;
    unsigned char           bPrefixNalAddingCtrl;
    unsigned char           bEnableSSEI;
    unsigned char           bSimulcastAVC;
    int                     iPaddingFlag;
    int                     iEntropyCodingModeFlag;

    unsigned char           bEnableFrameSkip;
    int                     iMaxBitrate;
    int                     iMaxQp;
    int                     iMinQp;
    unsigned int            uiMaxNalSize;

    unsigned char           bEnableLongTermReference;
    int                     iLTRRefNum;
    unsigned int            iLtrMarkPeriod;

    unsigned short          iMultipleThreadIdc;
    unsigned char           bUseLoadBalancing;

    int                     iLoopFilterDisableIdc;
    int                     iLoopFilterAlphaC0Offset;
    int                     iLoopFilterBetaOffset;

    unsigned char           bEnableDenoise;
    unsigned char           bEnableBackgroundDetection;
    unsigned char           bEnableAdaptiveQuant;
    unsigned char           bEnableFrameCroppingFlag;
    unsigned char           bEnableSceneChangeDetect;
    unsigned char           bIsLosslessLink;
    unsigned char           bFixRCOverShoot;
    int                     iIdrBitrateRatio;
} DiscSEncParamExt;

typedef struct {
    int iColorFormat;
    int iStride[4];
    unsigned char* pData[4];
    int iPicWidth;
    int iPicHeight;
    long long uiTimeStamp;
} DiscSSourcePicture;

typedef struct {
    unsigned char uiTemporalId;
    unsigned char uiSpatialId;
    unsigned char uiQualityId;
    int           eFrameType;
    unsigned char uiLayerType;
    int           iSubSeqId;
    int           iNalCount;
    int*          pNalLengthInByte;
    unsigned char* pBsBuf;
} DiscSLayerBSInfo;

typedef struct {
    int iLayerNum;
    DiscSLayerBSInfo sLayerInfo[128];
    int eFrameType;
    int iFrameSizeInBytes;
    long long uiTimeStamp;
} DiscSFrameBSInfo;

// ISVCEncoder C++ vtable layout (OpenH264 2.x).
// Note: ISVCEncoder has no virtual destructor at slot 0; Initialize is slot 0.
typedef struct DiscISVCEncoder DiscISVCEncoder;
typedef struct {
    int (__stdcall *Initialize)(DiscISVCEncoder* This, const DiscSEncParamBase* pParam);
    int (__stdcall *InitializeExt)(DiscISVCEncoder* This, const void* pParam);
    int (__stdcall *GetDefaultParams)(DiscISVCEncoder* This, void* pParam);
    int (__stdcall *Uninitialize)(DiscISVCEncoder* This);
    int (__stdcall *EncodeFrame)(DiscISVCEncoder* This, const DiscSSourcePicture* kpSrcPic, DiscSFrameBSInfo* pBsInfo);
    int (__stdcall *EncodeParameterSets)(DiscISVCEncoder* This, DiscSFrameBSInfo* pBsInfo);
    // OpenH264 2.x: int ForceIntraFrame(bool bIDR, int iLayerId = -1).
    // sizeof(bool) == 1 no MSVC, entao unsigned char + int preserva o ABI;
    // omitir iLayerId faz o encoder ler lixo de registrador (ForceCodingIDR vira no-op).
    int (__stdcall *ForceIntraFrame)(DiscISVCEncoder* This, unsigned char bIDR, int iLayerId);
    int (__stdcall *SetOption)(DiscISVCEncoder* This, int eOptionId, void* pOption);
    int (__stdcall *GetOption)(DiscISVCEncoder* This, int eOptionId, void* pOption);
} DiscISVCEncoderVtbl;

struct DiscISVCEncoder {
    const DiscISVCEncoderVtbl* lpVtbl;
};

typedef int (*PFN_WelsCreateSVCEncoder)(DiscISVCEncoder** ppEncoder);
typedef void (*PFN_WelsDestroySVCEncoder)(DiscISVCEncoder* pEncoder);

#define DISC_ENCODER_OPTION_SVC_ENCODE_PARAM_EXT 3
#define DISC_ENCODER_OPTION_BITRATE 5
#define DISC_ENCODER_OPTION_MAX_BITRATE 6
// Valores de ENCODER_OPTION em codec_app_def.h (OpenH264 2.4.1):
//   ENCODER_OPTION_IDR_INTERVAL = 1  (int*, periodo de IDR em frames)
//   ENCODER_OPTION_RC_FRAME_SKIP = 9 (bool*, permite o RC pular frames)
#define DISC_ENCODER_OPTION_IDR_INTERVAL 1
#define DISC_ENCODER_OPTION_RC_FRAME_SKIP 9

typedef struct {
    HMODULE dll;
    DiscISVCEncoder* enc;
    PFN_WelsDestroySVCEncoder destroy_fn;
    int width;
    int height;
    int fps;
    int bitrate_kbps;
    int hd_mode;
    int min_qp;
    int max_qp;
    uint8_t* i420;
    uint8_t* out_buf;
    int out_cap;
} DiscOpenH264;

#ifndef LOAD_LIBRARY_SEARCH_SYSTEM32
#define LOAD_LIBRARY_SEARCH_SYSTEM32 0x00000800
#endif

static int is_absolute_drive_path(const wchar_t* p) {
    if (!p) return 0;
    wchar_t c0 = p[0];
    int is_alpha = (c0 >= L'A' && c0 <= L'Z') || (c0 >= L'a' && c0 <= L'z');
    return is_alpha && p[1] == L':' && (p[2] == L'\\' || p[2] == L'/');
}

static inline uint8_t clamp_u8(int v) {
    if (v < 0) return 0;
    if (v > 255) return 255;
    return (uint8_t)v;
}

// oh264_bgra_to_i420_rows converte a faixa de linhas [y_start, y_end) (pares)
// de BGRA para I420 no buffer interno ctx->i420. Seguro para execução paralela
// em faixas disjuntas por goroutines no Go.
static void oh264_bgra_to_i420_rows(
    const uint8_t* bgra,
    int stride,
    int w,
    int h,
    uint8_t* dst,
    int y_start,
    int y_end
) {
    uint8_t* y_plane = dst;
    uint8_t* u_plane = dst + (size_t)w * (size_t)h;
    uint8_t* v_plane = u_plane + (size_t)(w / 2) * (size_t)(h / 2);
    const int half_w = w / 2;

    if (y_start < 0) y_start = 0;
    if (y_end > h) y_end = h;
    y_start &= ~1;
    y_end &= ~1;

    // BT.709 limited-range para HD (>= 720p), BT.601 limited-range para SD.
    int cyr, cyg, cyb;
    int cur, cug, cub;
    int cvr, cvg, cvb;
    if (w >= 1280 || h >= 720) {
        cyr = 47;  cyg = 157;  cyb = 16;
        cur = -26; cug = -86;  cub = 112;
        cvr = 112; cvg = -102; cvb = -10;
    } else {
        cyr = 66;  cyg = 129;  cyb = 25;
        cur = -38; cug = -74;  cub = 112;
        cvr = 112; cvg = -94;  cvb = -18;
    }

    for (int j = y_start; j < y_end; j += 2) {
        const uint8_t* row0 = bgra + (size_t)j * (size_t)stride;
        const uint8_t* row1 = row0 + stride;
        uint8_t* y_row0 = y_plane + (size_t)j * (size_t)w;
        uint8_t* y_row1 = y_row0 + w;
        uint8_t* u_row = u_plane + (size_t)(j / 2) * (size_t)half_w;
        uint8_t* v_row = v_plane + (size_t)(j / 2) * (size_t)half_w;

        for (int i = 0, uv = 0; i < w; i += 2, uv++) {
            const uint8_t* p00 = row0 + (size_t)i * 4;
            const uint8_t* p01 = p00 + 4;
            const uint8_t* p10 = row1 + (size_t)i * 4;
            const uint8_t* p11 = p10 + 4;

            int b00 = p00[0], g00 = p00[1], r00 = p00[2];
            int b01 = p01[0], g01 = p01[1], r01 = p01[2];
            int b10 = p10[0], g10 = p10[1], r10 = p10[2];
            int b11 = p11[0], g11 = p11[1], r11 = p11[2];

            y_row0[i]     = clamp_u8(((cyr * r00 + cyg * g00 + cyb * b00 + 128) >> 8) + 16);
            y_row0[i + 1] = clamp_u8(((cyr * r01 + cyg * g01 + cyb * b01 + 128) >> 8) + 16);
            y_row1[i]     = clamp_u8(((cyr * r10 + cyg * g10 + cyb * b10 + 128) >> 8) + 16);
            y_row1[i + 1] = clamp_u8(((cyr * r11 + cyg * g11 + cyb * b11 + 128) >> 8) + 16);

            int r_avg = (r00 + r01 + r10 + r11 + 2) >> 2;
            int g_avg = (g00 + g01 + g10 + g11 + 2) >> 2;
            int b_avg = (b00 + b01 + b10 + b11 + 2) >> 2;

            u_row[uv] = clamp_u8(((cur * r_avg + cug * g_avg + cub * b_avg + 128) >> 8) + 128);
            v_row[uv] = clamp_u8(((cvr * r_avg + cvg * g_avg + cvb * b_avg + 128) >> 8) + 128);
        }
    }
}

static void oh264_convert_stripe(
    DiscOpenH264* ctx,
    const uint8_t* bgra,
    int stride,
    int y_start,
    int y_end
) {
    if (!ctx || !ctx->i420 || !bgra) return;
    oh264_bgra_to_i420_rows(bgra, stride, ctx->width, ctx->height, ctx->i420, y_start, y_end);
}

static void bgra_to_i420(const uint8_t* bgra, int stride, int w, int h, uint8_t* dst) {
    oh264_bgra_to_i420_rows(bgra, stride, w, h, dst, 0, h);
}

static int oh264_init_ext(
    DiscISVCEncoder* enc,
    int w,
    int h,
    int fps,
    int bitrate_kbps,
    int hd_mode,
    int threads,
    int usage_type,
    int profile_idc,
    int cabac
) {
    DiscSEncParamExt ext;
    memset(&ext, 0, sizeof(ext));
    if (enc->lpVtbl->GetDefaultParams(enc, &ext) != 0) {
        return -1;
    }

    int eff_fps = fps > 0 ? fps : 30;
    int target_bps = (bitrate_kbps > 0 ? bitrate_kbps : 4000) * 1000;
    int max_bps = target_bps * 2;
    int min_qp = hd_mode ? 10 : 14;
    int max_qp = hd_mode ? 28 : 36;
    if (threads < 1) threads = 1;
    if (threads > 4) threads = 4;

    ext.iUsageType = usage_type;
    ext.iPicWidth = w;
    ext.iPicHeight = h;
    ext.iTargetBitrate = target_bps;
    ext.iMaxBitrate = max_bps;
    ext.iRCMode = DISC_OH264_RC_TIMESTAMP_MODE;
    ext.fMaxFrameRate = (float)eff_fps;

    ext.iTemporalLayerNum = 1;
    ext.iSpatialLayerNum = 1;
    ext.iComplexityMode = DISC_OH264_MEDIUM_COMPLEXITY;
    ext.uiIntraPeriod = (unsigned int)(eff_fps * 4);
    ext.iEntropyCodingModeFlag = cabac ? 1 : 0;
    ext.bEnableFrameSkip = 0;
    ext.iMinQp = min_qp;
    ext.iMaxQp = max_qp;
    ext.iMultipleThreadIdc = (unsigned short)threads;
    ext.bUseLoadBalancing = 1;
    ext.bEnableDenoise = 0;
    ext.bEnableBackgroundDetection = 1;
    ext.bEnableAdaptiveQuant = 1;
    ext.bEnableFrameCroppingFlag = 1;
    ext.bEnableSceneChangeDetect = 1;

    DiscSSpatialLayerConfig* sl = &ext.sSpatialLayers[0];
    sl->iVideoWidth = w;
    sl->iVideoHeight = h;
    sl->fFrameRate = (float)eff_fps;
    sl->iSpatialBitrate = target_bps;
    sl->iMaxSpatialBitrate = max_bps;
    sl->uiProfileIdc = profile_idc;
    if (threads > 1) {
        sl->sSliceArgument.uiSliceMode = DISC_OH264_SM_FIXEDSLCNUM_SLICE;
        sl->sSliceArgument.uiSliceNum = (unsigned int)threads;
    } else {
        sl->sSliceArgument.uiSliceMode = DISC_OH264_SM_SINGLE_SLICE;
        sl->sSliceArgument.uiSliceNum = 1;
    }
    // VUI colorimetry casando exatamente com bgra_to_i420:
    // BT.709 limited-range (16-235) para >= 720p; BT.601 para SD.
    sl->bVideoSignalTypePresent = 1;
    sl->uiVideoFormat = 5; // unspecified
    sl->bFullRange = 0;    // limited 16-235
    sl->bColorDescriptionPresent = 1;
    if (w >= 1280 || h >= 720) {
        sl->uiColorPrimaries = 1;
        sl->uiTransferCharacteristics = 1;
        sl->uiColorMatrix = 1;
    } else {
        sl->uiColorPrimaries = 6;
        sl->uiTransferCharacteristics = 6;
        sl->uiColorMatrix = 6;
    }

    return enc->lpVtbl->InitializeExt(enc, &ext);
}

static DiscOpenH264* oh264_create_ext(
    const wchar_t* dll_path,
    int w,
    int h,
    int fps,
    int bitrate_kbps,
    int hd_mode,
    int threads
) {
    if (!is_absolute_drive_path(dll_path)) return NULL;
    if (w < 2 || h < 2 || (w & 1) != 0 || (h & 1) != 0 || w > 16384 || h > 16384) return NULL;

    HMODULE dll = LoadLibraryExW(dll_path, NULL, LOAD_LIBRARY_SEARCH_SYSTEM32);
    if (!dll) return NULL;

    PFN_WelsCreateSVCEncoder create_fn = (PFN_WelsCreateSVCEncoder)GetProcAddress(dll, "WelsCreateSVCEncoder");
    PFN_WelsDestroySVCEncoder destroy_fn = (PFN_WelsDestroySVCEncoder)GetProcAddress(dll, "WelsDestroySVCEncoder");
    if (!create_fn || !destroy_fn) {
        FreeLibrary(dll);
        return NULL;
    }

    DiscISVCEncoder* enc = NULL;
    if (create_fn(&enc) != 0 || !enc) {
        FreeLibrary(dll);
        return NULL;
    }

    int eff_fps = fps > 0 ? fps : 30;
    int eff_bitrate = bitrate_kbps > 0 ? bitrate_kbps : 4000;
    if (threads < 1) threads = 1;
    if (threads > 4) threads = 4;

    // Tenta InitializeExt com Main+CABAC (CAMERA_VIDEO_REAL_TIME preserva P-frames
    // em OpenH264 2.4.1 — SCREEN_CONTENT_REAL_TIME gera all-IDR), depois fallback
    // Baseline+CAVLC e, em último caso, Initialize(SEncParamBase).
    int rc = oh264_init_ext(enc, w, h, eff_fps, eff_bitrate, hd_mode, threads,
                            DISC_OH264_CAMERA_VIDEO_REAL_TIME, DISC_OH264_PRO_MAIN, 1);
    if (rc != 0) {
        rc = oh264_init_ext(enc, w, h, eff_fps, eff_bitrate, hd_mode, threads,
                            DISC_OH264_CAMERA_VIDEO_REAL_TIME, DISC_OH264_PRO_BASELINE, 0);
    }
    if (rc != 0) {
        DiscSEncParamBase param;
        memset(&param, 0, sizeof(param));
        param.iUsageType = DISC_OH264_CAMERA_VIDEO_REAL_TIME;
        param.iPicWidth = w;
        param.iPicHeight = h;
        param.iTargetBitrate = eff_bitrate * 1000;
        param.iRCMode = DISC_OH264_RC_TIMESTAMP_MODE;
        param.fMaxFrameRate = (float)eff_fps;
        rc = enc->lpVtbl->Initialize(enc, &param);
    }
    if (rc != 0) {
        destroy_fn(enc);
        FreeLibrary(dll);
        return NULL;
    }

    {
        int idr_interval = eff_fps * 4;
        if (enc->lpVtbl->SetOption(enc, DISC_ENCODER_OPTION_IDR_INTERVAL, &idr_interval) != 0) {
            fprintf(stderr, "[openh264] SetOption(IDR_INTERVAL=%d) falhou; IDR periodico pode nao ser aplicado\n", idr_interval);
        }
        unsigned char frame_skip = 0;
        if (enc->lpVtbl->SetOption(enc, DISC_ENCODER_OPTION_RC_FRAME_SKIP, &frame_skip) != 0) {
            fprintf(stderr, "[openh264] SetOption(RC_FRAME_SKIP=0) falhou; RC pode pular frames\n");
        }
        typedef struct { int iLayer; int iBitrate; } SBitrateInfo;
        SBitrateInfo max_bi = {0, eff_bitrate * 2000};
        enc->lpVtbl->SetOption(enc, DISC_ENCODER_OPTION_MAX_BITRATE, &max_bi);
    }

    DiscOpenH264* ctx = (DiscOpenH264*)calloc(1, sizeof(DiscOpenH264));
    if (!ctx) {
        enc->lpVtbl->Uninitialize(enc);
        destroy_fn(enc);
        FreeLibrary(dll);
        return NULL;
    }
    size_t i420_bytes = (size_t)w * (size_t)h * 3 / 2;
    ctx->i420 = (uint8_t*)malloc(i420_bytes);
    if (!ctx->i420) {
        free(ctx);
        enc->lpVtbl->Uninitialize(enc);
        destroy_fn(enc);
        FreeLibrary(dll);
        return NULL;
    }
    ctx->dll = dll;
    ctx->enc = enc;
    ctx->destroy_fn = destroy_fn;
    ctx->width = w;
    ctx->height = h;
    ctx->fps = eff_fps;
    ctx->bitrate_kbps = eff_bitrate;
    ctx->hd_mode = hd_mode ? 1 : 0;
    ctx->min_qp = hd_mode ? 10 : 14;
    ctx->max_qp = hd_mode ? 28 : 36;
    return ctx;
}

static DiscOpenH264* oh264_create(const wchar_t* dll_path, int w, int h, int fps, int bitrate_kbps) {
    return oh264_create_ext(dll_path, w, h, fps, bitrate_kbps, 0, 1);
}

static int oh264_encode_i420(
    DiscOpenH264* ctx,
    int64_t pts_ms,
    int force_idr,
    uint8_t** out_data,
    int* out_len,
    int* out_is_keyframe
) {
    if (!ctx || !ctx->enc || !ctx->i420) return -1;
    if (force_idr) {
        ctx->enc->lpVtbl->ForceIntraFrame(ctx->enc, 1, -1);
    }

    DiscSSourcePicture pic;
    memset(&pic, 0, sizeof(pic));
    pic.iColorFormat = DISC_OH264_CSP_I420;
    pic.iPicWidth = ctx->width;
    pic.iPicHeight = ctx->height;
    pic.iStride[0] = ctx->width;
    pic.iStride[1] = ctx->width / 2;
    pic.iStride[2] = ctx->width / 2;
    pic.pData[0] = ctx->i420;
    pic.pData[1] = ctx->i420 + (ctx->width * ctx->height);
    pic.pData[2] = pic.pData[1] + ((ctx->width / 2) * (ctx->height / 2));
    pic.uiTimeStamp = pts_ms;

    DiscSFrameBSInfo info;
    memset(&info, 0, sizeof(info));
    if (ctx->enc->lpVtbl->EncodeFrame(ctx->enc, &pic, &info) != 0) {
        return -2;
    }
    if (info.eFrameType == DISC_OH264_FRAME_SKIP || info.iFrameSizeInBytes <= 0) {
        *out_data = NULL;
        *out_len = 0;
        *out_is_keyframe = 0;
        return 0;
    }

    if (info.iFrameSizeInBytes > ctx->out_cap) {
        uint8_t* grown = (uint8_t*)realloc(ctx->out_buf, (size_t)info.iFrameSizeInBytes);
        if (!grown) return -3;
        ctx->out_buf = grown;
        ctx->out_cap = info.iFrameSizeInBytes;
    }

    if (info.iLayerNum < 0 || info.iLayerNum > 128) {
        return -4;
    }

    int off = 0;
    for (int i = 0; i < info.iLayerNum; i++) {
        DiscSLayerBSInfo* layer = &info.sLayerInfo[i];
        if (!layer->pBsBuf || !layer->pNalLengthInByte || layer->iNalCount <= 0) {
            continue;
        }
        int layer_bytes = 0;
        for (int j = 0; j < layer->iNalCount; j++) {
            int nlen = layer->pNalLengthInByte[j];
            if (nlen > 0) {
                layer_bytes += nlen;
            }
        }
        if (layer_bytes <= 0) {
            continue;
        }
        if (off + layer_bytes > ctx->out_cap) {
            int new_cap = off + layer_bytes;
            uint8_t* grown = (uint8_t*)realloc(ctx->out_buf, (size_t)new_cap);
            if (!grown) return -3;
            ctx->out_buf = grown;
            ctx->out_cap = new_cap;
        }
        memcpy(ctx->out_buf + off, layer->pBsBuf, (size_t)layer_bytes);
        off += layer_bytes;
    }

    *out_data = ctx->out_buf;
    *out_len = off;
    *out_is_keyframe = (info.eFrameType == DISC_OH264_FRAME_IDR) ? 1 : 0;
    return 0;
}

static int oh264_encode_bgra(
    DiscOpenH264* ctx,
    const uint8_t* bgra,
    int stride,
    int64_t pts_ms,
    int force_idr,
    uint8_t** out_data,
    int* out_len,
    int* out_is_keyframe
) {
    if (!ctx || !ctx->enc || !bgra) return -1;
    bgra_to_i420(bgra, stride, ctx->width, ctx->height, ctx->i420);
    return oh264_encode_i420(ctx, pts_ms, force_idr, out_data, out_len, out_is_keyframe);
}

static int oh264_set_bitrate(DiscOpenH264* ctx, int bitrate_kbps) {
    if (!ctx || !ctx->enc || bitrate_kbps <= 0) return -1;
    typedef struct { int iLayer; int iBitrate; } SBitrateInfo;
    int max_mult = ctx->hd_mode ? 2000 : 1500;
    SBitrateInfo max_bi = {0, bitrate_kbps * max_mult};
    SBitrateInfo bi = {0, bitrate_kbps * 1000};
    int rc;
    if (bitrate_kbps > ctx->bitrate_kbps) {
        ctx->enc->lpVtbl->SetOption(ctx->enc, DISC_ENCODER_OPTION_MAX_BITRATE, &max_bi);
        rc = ctx->enc->lpVtbl->SetOption(ctx->enc, DISC_ENCODER_OPTION_BITRATE, &bi);
    } else {
        rc = ctx->enc->lpVtbl->SetOption(ctx->enc, DISC_ENCODER_OPTION_BITRATE, &bi);
        ctx->enc->lpVtbl->SetOption(ctx->enc, DISC_ENCODER_OPTION_MAX_BITRATE, &max_bi);
    }
    if (rc == 0) {
        ctx->bitrate_kbps = bitrate_kbps;
    }
    return rc;
}

static void oh264_destroy(DiscOpenH264* ctx) {
    if (!ctx) return;
    if (ctx->enc) {
        ctx->enc->lpVtbl->Uninitialize(ctx->enc);
        if (ctx->destroy_fn) ctx->destroy_fn(ctx->enc);
    }
    if (ctx->dll) FreeLibrary(ctx->dll);
    if (ctx->i420) free(ctx->i420);
    if (ctx->out_buf) free(ctx->out_buf);
    free(ctx);
}
